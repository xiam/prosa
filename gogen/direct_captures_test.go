package gogen

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

func fixtureBindings(t *testing.T, name string) *Bindings {
	t.Helper()
	file, err := os.Open(filepath.Join("testdata/hostbindings", name+".bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	b, err := ReadBindings(file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func copySQLFixture(t *testing.T, dir, name string) string {
	t.Helper()
	for _, file := range []string{name + ".prosa", "shared/count.prosa"} {
		data, err := os.ReadFile(filepath.Join("testdata/hostbindings", file))
		if err != nil {
			t.Fatal(err)
		}
		put(t, dir, file, string(data))
	}
	return filepath.Join(dir, name+".prosa")
}
func TestDirectCapturesSQL(t *testing.T) {
	for _, name := range []string{"top", "limit"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := copySQLFixture(t, dir, name)
			b := fixtureBindings(t, name)
			code := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			mutation := strings.Replace(string(original), "shared.Count->count", "shared.Count->count shared.Count", 1)
			put(t, dir, name+".prosa", mutation)
			_, err = Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			var diagnostic *f.Diagnostic
			at := strings.Index(mutation, "shared.Count->count shared.Count") + len("shared.Count->count ")
			if !errors.As(err, &diagnostic) || diagnostic.Span.Start != at || diagnostic.Line != 4 || string(diagnostic.Span.Source) != path || !strings.Contains(diagnostic.Message, "must be directly captured") {
				t.Fatalf("%#v %v", diagnostic, err)
			}
			// Omission preserves the previous behavior, including acceptance of a bare
			// occurrence, and adds no code changes to a valid grammar.
			ruleName := map[string]string{"top": "Top", "limit": "Limit"}[name]
			binding := b.Rules[ruleName]
			binding.RequireDirectCaptures = nil
			b.Rules[ruleName] = binding
			if _, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b}); err != nil {
				t.Fatal("compatibility", err)
			}
			put(t, dir, name+".prosa", string(original))
			compatible := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			if string(code) != string(compatible) {
				t.Fatal("validation-only option changed generated code")
			}
		})
	}
}
func TestDirectCapturesAlternativesGroupsAndCounts(t *testing.T) {
	for _, tc := range []struct {
		body   string
		fields map[string]Field
		valid  bool
	}{
		{"Count->first | Count->second", map[string]Field{"first": {"Count", "optional"}, "second": {"Count", "optional"}}, true},
		{"(Count | Count)->value", map[string]Field{"value": {"Count", "required"}}, true},
		{"((Count)->value)?", map[string]Field{"value": {"Count", "optional"}}, true},
		{"(Count->value)*", map[string]Field{"value": {"Count", "list"}}, true},
		{"(Count->value)+", map[string]Field{"value": {"Count", "list"}}, true},
		{"(Count->value){2}", map[string]Field{"value": {"Count", "list"}}, true},
		{"Count->value Count?", map[string]Field{"value": {"Count", "required"}}, false},
		{"Count->value (Count)*", map[string]Field{"value": {"Count", "required"}}, false},
		{"Count->value Count{0}", map[string]Field{"value": {"Count", "required"}}, false},
		{"Count->value | Count", map[string]Field{"value": {"Count", "optional"}}, false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			dir := t.TempDir()
			path := put(t, dir, "entry.prosa", "language Counts\nnode Count = Number\nroot File = "+tc.body+"\n")
			b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Count": {Slot: `"count"`, Kind: `"count"`}, "File": {Slot: `"file"`, Kind: `"file"`, Fields: tc.fields, RequireDirectCaptures: []string{"Count"}}}}
			_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
			if !tc.valid && !strings.Contains(err.Error(), "must be directly captured") {
				t.Fatal(err)
			}
		})
	}
}
func TestDirectCapturesResolvedIdentity(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "shared/count.prosa", "node Count = Number\n")
	path := put(t, dir, "entry.prosa", "language Counts\nimport \"shared/count.prosa\" as shared\nnode Count = Other\nroot File = shared.Count->value Count?\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}, "Other": {Kind: "token", Rule: `p.Tok(p.Kind("Other"))`}}, Rules: map[string]RuleBinding{
		"shared/count.prosa#Count": {Slot: `"count"`, Kind: `"count"`}, "entry.prosa#Count": {Slot: `"other"`, Kind: `"other"`},
		"File": {Slot: `"file"`, Kind: `"file"`, Fields: map[string]Field{"value": {"shared/count.prosa#Count", "required"}}, RequireDirectCaptures: []string{"shared/count.prosa#Count"}},
	}}
	emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	binding := b.Rules["File"]
	binding.RequireDirectCaptures = []string{"Count"}
	b.Rules["File"] = binding
	if _, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "ambiguous direct-capture") {
		t.Fatal(err)
	}
	// A bare reference of the imported identity fails even though the local
	// same-named declaration is an unrelated, fully bound rule.
	binding.RequireDirectCaptures = []string{"shared/count.prosa#Count"}
	b.Rules["File"] = binding
	put(t, dir, "entry.prosa", "language Counts\nimport \"shared/count.prosa\" as shared\nnode Count = Other\nroot File = shared.Count->value shared.Count Count?\n")
	if _, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "must be directly captured") {
		t.Fatal(err)
	}
}
func TestDirectCapturesExternalNodesAndValidationClosure(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "entry.prosa", "language Join\nnode Join = Table->table (Comparison->condition)?\nroot File = Join\n")
	b := &Bindings{Operands: map[string]Operand{"Table": {Kind: "node", Rule: `p.Ref("table")`}, "Comparison": {Kind: "node", Rule: `p.Ref("comparison")`}}, Rules: map[string]RuleBinding{"Join": {Slot: `"join"`, Kind: `"join"`, Fields: map[string]Field{"table": {"Table", "required"}, "condition": {"Comparison", "optional"}}, RequireDirectCaptures: []string{"Table", "Comparison"}}, "File": {}}}
	emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	// Select another rule: unused entry declarations and imported dependencies
	// still receive the new check before rendering.
	put(t, dir, "join.prosa", "node Join = Table->table Table (Comparison->condition)?\n")
	put(t, dir, "entry.prosa", "language Join\nimport \"join.prosa\" as joins\nnode Unused = joins.Join\nroot File = Table\n")
	b.Rules["Unused"] = RuleBinding{}
	_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b, EntryRule: "File"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || string(d.Span.Source) != filepath.Join(dir, "join.prosa") || d.Span.Start != 25 {
		t.Fatalf("%#v %v", d, err)
	}
}
func TestDirectCapturesUnknownOperand(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "entry.prosa", "language Counts\nroot File = Number->value\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"File": {Slot: `"file"`, Kind: `"file"`, Fields: map[string]Field{"value": {"Number", "required"}}, RequireDirectCaptures: []string{"Missing"}}}}
	if _, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "is not referenced") {
		t.Fatal(err)
	}
}

func TestDirectCapturesSQLRuntime(t *testing.T) {
	dir := t.TempDir()
	top := copySQLFixture(t, dir, "top")
	limit := copySQLFixture(t, dir, "limit")
	tb, lb := fixtureBindings(t, "top"), fixtureBindings(t, "limit")
	tb.Prefix = "Top"
	lb.Prefix = "Limit"
	topCode := emit(t, compile(t, top, "", tb), Options{Package: "generated", Bindings: tb})
	limitCode := emit(t, compile(t, limit, "", lb), Options{Package: "generated", Bindings: lb})
	// Both Count field names in this alternative grammar satisfy the requirement.
	source, err := os.ReadFile(limit)
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "limit.prosa", strings.Replace(string(source), "shared.Count->count", "shared.Count->first", 1))
	ab := fixtureBindings(t, "limit")
	ab.Prefix = "Alternative"
	binding := ab.Rules["Limit"]
	binding.Fields["first"] = Field{"Count", "optional"}
	binding.Fields["count"] = Field{"Count", "optional"}
	ab.Rules["Limit"] = binding
	alternateCode := emit(t, compile(t, limit, "", ab), Options{Package: "generated", Bindings: ab})
	lexer := put(t, dir, "lexer.prosa", "language SQLLex\ntoken TopKeyword = \"TOP\"\ntoken WithKeyword = \"WITH\"\ntoken TiesKeyword = \"TIES\"\ntoken LimitKeyword = \"LIMIT\"\ntoken OffsetKeyword = \"OFFSET\"\ntoken Number = [0-9]+\ntoken Space = \" \"+\nroot File = \"(\" \")\" \",\"\n")
	lexerCode := emit(t, compile(t, lexer, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"top.go": string(topCode), "limit.go": string(limitCode), "alternative.go": string(alternateCode), "lexer.go": string(lexerCode), "host_test.go": `package generated
import("testing";"strconv";p "github.com/xiam/leafkit/parser")
func nonnegative(v p.View)bool{tokens:=v.Parts.Tokens("");if len(tokens)!=1{return false};n,err:=strconv.Atoi(tokens[0].Text);return err==nil&&n>=0}
func positive(v p.View)bool{tokens:=v.Parts.Tokens("");if len(tokens)!=1{return false};n,err:=strconv.Atoi(tokens[0].Text);return err==nil&&n>0}
func parseClause(input string,rule p.Rule)(*Node,error){tokens,err:=Tokens("sql",input);if err!=nil{return nil,err};filtered:=tokens[:0];for _,t:=range tokens{if t.Kind!="Space"{filtered=append(filtered,t)}};engine,err:=p.Configure(p.Grammar{Start:"clause",Rules:map[string]p.Rule{"clause":rule}},Builders(),p.Limits{});if err!=nil{return nil,err};root,_,err:=engine.Start(&tokenSource{"sql",filtered,len(input)},"").Run();if err!=nil{return nil,err};return root.Children[0],nil}
func TestClauses(t *testing.T){for _,tc:=range []struct{input,field,want string;rule p.Rule}{{"TOP (1)","count","1",TopTop()},{"TOP (1) WITH TIES","count","1",TopTop()},{"LIMIT 2,10","count","10",LimitLimit()},{"LIMIT 10 OFFSET 2","count","10",LimitLimit()},{"LIMIT 0","count","0",LimitLimit()},{"LIMIT 2,10","first","10",AlternativeLimit()},{"LIMIT 10","count","10",AlternativeLimit()}}{root,err:=parseClause(tc.input,tc.rule);if err!=nil{t.Fatal(tc.input,err)};if root.Fields[tc.field][0].Node.Tokens[0].Text!=tc.want{t.Fatal(tc.input,root)}};for _,tc:=range []struct{input string;rule p.Rule}{{"TOP (1 2)",TopTop()},{"LIMIT 2,10 11",LimitLimit()}}{if _,err:=parseClause(tc.input,tc.rule);err==nil{t.Fatal("accepted",tc.input)}}}
`})
}
func TestDirectCapturesOtherInternalOperands(t *testing.T) {
	for _, tc := range []struct{ fixture, rule, operand, from, to string }{
		{"top", "Top", "WithTies", "(WithTies->ties)?", "(WithTies->ties)? WithTies"},
		{"limit", "Limit", "Offset", "Offset->offset", "Offset->offset Offset"},
	} {
		t.Run(tc.operand, func(t *testing.T) {
			dir := t.TempDir()
			path := copySQLFixture(t, dir, tc.fixture)
			b := fixtureBindings(t, tc.fixture)
			binding := b.Rules[tc.rule]
			binding.RequireDirectCaptures = append(binding.RequireDirectCaptures, tc.operand)
			b.Rules[tc.rule] = binding
			emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			put(t, dir, tc.fixture+".prosa", strings.Replace(string(source), tc.from, tc.to, 1))
			if _, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "operand "+tc.operand+" must be directly captured") {
				t.Fatal(err)
			}
		})
	}
}
