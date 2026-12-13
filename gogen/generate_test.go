package gogen

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

func put(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}
func compile(t *testing.T, path, selected string, b *Bindings) *f.Program {
	t.Helper()
	p, err := f.Compile(path, f.Options{Selected: selected, External: b.External()})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func emit(t *testing.T, p *f.Program, options Options) []byte {
	t.Helper()
	a, err := Generate(p, options)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate(p, options)
	if err != nil || string(a) != string(b) {
		t.Fatalf("nondeterministic generation: %v", err)
	}
	return a
}
func runGenerated(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	mod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "go.mod", strings.Replace(string(mod), "module github.com/xiam/prosa", "module fixture", 1))
	sum, err := os.ReadFile("../go.sum")
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "go.sum", string(sum))
	for name, body := range files {
		put(t, dir, name, body)
	}
	cmd := exec.Command("go", "test", "-tags", "calls_example", "-mod=readonly", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated parser: %v\n%s", err, out)
	}
}

func TestAssignments(t *testing.T) {
	p := compile(t, "../examples/assignments/assignments.prosa", "", nil)
	code := emit(t, p, Options{Package: "generated"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package generated
import("testing"; "github.com/xiam/leafkit/parser")
func TestAssignments(t *testing.T){
 root,err:=Parse("input","x=12,y=x");if err!=nil{t.Fatal(err)}
 items:=root.Fields["items"];if root.Info().Kind!="File"||len(items)!=2{t.Fatalf("root: %#v",root)}
 for i,want:=range []string{"12","x"}{n:=items[i].Node;if n.Info().Kind!="Assignment"{t.Fatal(n)};name:=n.Fields["name"][0].Token;value:=n.Fields["value"][0].Token;if name.Text!=[]string{"x","y"}[i]||value.Text!=want||value.Kind!=[]parser.TokenKind{"Number","Identifier"}[i]{t.Fatalf("captures: %#v %#v",name,value)}}
 for _,input:=range []string{"x=","x=12,","x=12!!","x = 12",""}{if _,err:=Parse("input",input);err==nil{t.Fatalf("accepted %q",input)}}
}
`})
}
func TestLexicalPrecedenceAndEnds(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "entry.prosa", `language Keywords
class D = 0-9
class L = a-z
token If = "if"
token Identifier = L+
token Number = D+ "0"
root File = ("if" | Identifier | Number | "==" | "=")->value
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package generated
import "testing"
func TestTokens(t *testing.T){for _,tc:=range []struct{input,kind string}{{"if","If"},{"iffy","Identifier"},{"120","Number"},{"==","$literal1"},{"=","$literal2"}}{tokens,err:=Tokens("input",tc.input);if err!=nil||len(tokens)!=1||string(tokens[0].Kind)!=tc.kind||tokens[0].Text!=tc.input{t.Fatalf("%q: %v %v",tc.input,tokens,err)};root,err:=Parse("input",tc.input);if err!=nil||root.Fields["value"][0].Token.Text!=tc.input{t.Fatalf("%q: %v %v",tc.input,root,err)}}}
`})
}
func sqlBindings(prefix string) *Bindings {
	return &Bindings{Prefix: prefix, Imports: map[string]string{"tree": "github.com/xiam/leafkit/tree"}, Operands: map[string]Operand{
		"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}, "TopKeyword": {Kind: "token", Rule: `p.Drop(p.Tok(p.Kind("TopKeyword")))`}, "WithKeyword": {Kind: "token", Rule: `p.Drop(p.Tok(p.Kind("WithKeyword")))`}, "TiesKeyword": {Kind: "token", Rule: `p.Drop(p.Tok(p.Kind("TiesKeyword")))`},
	}, Rules: map[string]RuleBinding{
		"Count":    {Slot: `"count"`, Kind: `tree.Kind("number")`, Guard: "positive", ExactToken: "Number"},
		"WithTies": {Slot: `"ties"`, Kind: `tree.Kind("ties")`, RequiredTokens: []string{"TiesKeyword"}},
		"Top":      {Slot: `"top"`, Kind: `tree.Kind("top")`, Fields: map[string]Field{"count": {"Count", "required"}, "ties": {"WithTies", "optional"}}},
	}}
}
func sqlFiles(t *testing.T, dir string) string {
	t.Helper()
	for _, name := range []string{"top.prosa", "shared/count.prosa"} {
		data, err := os.ReadFile(filepath.Join("testdata/hostbindings", name))
		if err != nil {
			t.Fatal(err)
		}
		put(t, dir, name, string(data))
	}
	return filepath.Join(dir, "top.prosa")
}
func TestSQLHostAndFragmentBindings(t *testing.T) {
	dir := t.TempDir()
	path := sqlFiles(t, dir)
	b := sqlBindings("Prosa")
	code := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b, EntryRule: "Top"})
	// The same Count fragment is generated for two independent host bindings.
	a := &Bindings{Prefix: "A", Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Count": {Slot: `"a"`, Kind: `tree.Kind("a")`, ExactToken: "Number"}}, Imports: map[string]string{"tree": "github.com/xiam/leafkit/tree"}}
	c := &Bindings{Prefix: "B", Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("OtherNumber"))`}}, Rules: map[string]RuleBinding{"Count": {Slot: `"b"`, Kind: `tree.Kind("b")`, ExactToken: "Number"}}, Imports: map[string]string{"tree": "github.com/xiam/leafkit/tree"}}
	count := filepath.Join(dir, "shared/count.prosa")
	ca := emit(t, compile(t, count, "Count", a), Options{Package: "generated", Bindings: a})
	cb := emit(t, compile(t, count, "Count", c), Options{Package: "generated", Bindings: c})
	lexer := put(t, dir, "lexer.prosa", `language SQLLex
class D = 0-9
token SelectKeyword = "SELECT"
token TopKeyword = "TOP"
token WithKeyword = "WITH"
token TiesKeyword = "TIES"
token Identifier = [a-z]+
token Number = D+
token Space = " "+
root File = "(" ")"
`)
	lc := emit(t, compile(t, lexer, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"top.go": string(code), "a.go": string(ca), "b.go": string(cb), "lexer.go": string(lc), "host_test.go": `package generated
import("testing";"strconv";p "github.com/xiam/leafkit/parser";"github.com/xiam/leafkit/tree")
func positive(v p.View)bool{ts:=v.Parts.Tokens("");if len(ts)!=1{return false};n,e:=strconv.Atoi(ts[0].Text);return e==nil&&n>0}
func parseHost(input string,rule p.Rule)(*Node,error){ts,err:=Tokens("sql",input);if err!=nil{return nil,err};filtered:=ts[:0];for _,t:=range ts{if t.Kind!="Space"{filtered=append(filtered,t)}};engine,err:=p.Configure(p.Grammar{Start:"select",Rules:map[string]p.Rule{"select":rule}},Builders(),p.Limits{});if err!=nil{return nil,err};n,_,err:=engine.Start(&tokenSource{tree.SourceID("sql"),filtered,len(input)},"").Run();return n,err}
func TestSQL(t *testing.T){
 rule:=p.Seq(p.Drop(p.Tok(p.Kind("SelectKeyword"))),ProsaTop(),p.Drop(p.Tok(p.Kind("Identifier"))))
 for _,input:=range []string{"SELECT TOP(12) x","SELECT TOP(12) WITH TIES x"}{n,err:=parseHost(input,rule);if err!=nil{t.Fatal(input,err)};top:=n.Children[0];if top.Fields["count"][0].Node.Tokens[0].Text!="12"{t.Fatal(top)}}
 for _,input:=range []string{"SELECT TOP(0) x","SELECT TOP() x","SELECT TOP(1) WITH x"}{if _,err:=parseHost(input,rule);err==nil{t.Fatal("accepted",input)}}
 if _,err:=parseHost("12",ACount());err!=nil{t.Fatal(err)}
 // Host B uses a distinct lexical kind, while sharing the exact same source.
 ts:=[]p.Token{{Kind:"OtherNumber",Text:"12",Span:tree.Span{Source:"b",Start:0,End:2}}};e,err:=p.Configure(p.Grammar{Start:"b",Rules:map[string]p.Rule{"b":BCount()}},Builders(),p.Limits{});if err!=nil{t.Fatal(err)};if _,_,err=e.Start(&tokenSource{"b",ts,2},"").Run();err!=nil{t.Fatal(err)}
}
`})
}
func TestSQLConsumptionDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, file, source, want string
		line                     int
	}{
		{"optional-count", "shared/count.prosa", "node Count = Number?\n", "exactly one Number", 1},
		{"missing-ties", "top.prosa", `language TSQLTop
import "shared/count.prosa" as shared
node WithTies = WithKeyword TiesKeyword | WithKeyword
root Top = TopKeyword "(" shared.Count->count ")" (WithTies->ties)?
`, "TiesKeyword on every successful branch", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := sqlFiles(t, dir)
			put(t, dir, tc.file, tc.source)
			b := sqlBindings("Prosa")
			_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
			var d *f.Diagnostic
			if !errors.As(err, &d) || !strings.Contains(d.Message, tc.want) || d.Line != tc.line || string(d.Span.Source) != filepath.Join(dir, tc.file) {
				t.Fatalf("diagnostic: %#v (%v)", d, err)
			}
		})
	}
}

func TestHostParametersAndLookahead(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "name.prosa", `language MySQLName
node QuotedName = BacktickName
root Name = InheritedName | QuotedName
`)
	b := &Bindings{Prefix: "prosa", Operands: map[string]Operand{"BacktickName": {Kind: "token", Rule: `p.Tok(p.Kind("backtick"))`}, "InheritedName": {Kind: "node", Rule: "inherited"}}, Rules: map[string]RuleBinding{
		"QuotedName": {Slot: `"name"`, Kind: `tree.Kind("name")`, ExactToken: "BacktickName"},
		"Name":       {Parameters: []Parameter{{"inherited", "p.Rule"}}, Arguments: []string{"inherited"}, Lookahead: 2},
	}, Imports: map[string]string{"tree": "github.com/xiam/leafkit/tree", "unused": "example.invalid/unused"}}
	code := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	if !strings.Contains(string(code), "Lookahead: 2") || strings.Contains(string(code), "example.invalid") {
		t.Fatal(string(code))
	}
	// Compile a host composition without requiring Prosa at runtime.
	runGenerated(t, map[string]string{"rules.go": string(code), "host_test.go": `package generated
import("testing";p "github.com/xiam/leafkit/parser")
func TestComposition(t *testing.T){_ = prosaName(p.Tok(p.Kind("name")))}
`})
}
func TestValidationScopeAndUnsupported(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"node Unused = (Identifier Identifier)->bad\n", "exactly one direct"},
		{"node Unused = Unused\n", "zero-progress"},
		{"pattern Unused = Unused\n", "unsupported recursive lexical"},
		{"token Unused = [a-z]*\n", "empty input"},
		{"skip Unused = \" \"*\n", "empty input"},
		{"node Unused = Identifier{1001}\n", "unsupported exact count"},
		{"node Unused = (Identifier?)*\n", "possibly non-consuming"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir := t.TempDir()
			path := put(t, dir, "entry.prosa", "language Valid\ntoken Identifier = [a-z]+\nroot File = Identifier\n"+tc.body)
			_, err := Generate(compile(t, path, "", nil), Options{Package: "generated"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s: %v", tc.want, err)
			}
		})
	}
	// A selected fragment emits only the reachable token, while validation still
	// examines unused entry declarations and their imported dependencies.
	dir := t.TempDir()
	put(t, dir, "dep.prosa", "node Invalid = (Number Number)->bad\n")
	path := put(t, dir, "fragment.prosa", "import \"dep.prosa\" as dep\nnode Count = Number\nnode Unused = dep.Invalid\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Count": {}, "Unused": {}, "Invalid": {}}}
	_, err := Generate(compile(t, path, "Count", b), Options{Package: "generated", Bindings: b})
	var d *f.Diagnostic
	if !errors.As(err, &d) || string(d.Span.Source) != filepath.Join(dir, "dep.prosa") {
		t.Fatalf("imported unused validation: %v", err)
	}
}
func TestFragmentEmissionAndLexicalCoverage(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "fragment.prosa", `class A = i[a-z] | ^[a-z | A-Z | 0-9]
pattern Two = "" A{02}
token Pair = Two
token Unused = "unused"
node PairNode = Pair->pair
`)
	code := emit(t, compile(t, path, "PairNode", nil), Options{Package: "generated"})
	if strings.Contains(string(code), "ProsaUnused") {
		t.Fatal("emitted unreachable token")
	}
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package generated
import "testing"
func TestCoverage(t *testing.T){for _,input:=range []string{"Ab","ſK","!?"}{root,err:=Parse("input",input);if err!=nil||root.Fields["pair"][0].Token.Text!=input{t.Fatalf("%q: %v %v",input,root,err)}};if _,err:=Parse("input","12");err==nil{t.Fatal("accepted digits")}}
`})
}
func TestBindingValidation(t *testing.T) {
	for _, src := range []string{`{"typo":true}`, `{} {}`, `{"operands":{"Number":{"kind":"token","typo":"x"}}}`} {
		if _, err := ReadBindings(strings.NewReader(src)); err == nil {
			t.Fatal("accepted", src)
		}
	}
	dir := t.TempDir()
	path := put(t, dir, "count.prosa", "node Count = Number\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Count": {ExactToken: "Missing"}}}
	_, err := Generate(compile(t, path, "Count", b), Options{Package: "generated", Bindings: b})
	if err == nil || !strings.Contains(err.Error(), "bound token") {
		t.Fatal(err)
	}
	if _, err := f.Compile(path, f.Options{Selected: "Count"}); err == nil || !strings.Contains(err.Error(), "count.prosa:1") {
		t.Fatal("unbound source location", err)
	}
}

func TestHostCaptureAndUnusedConsumptionValidation(t *testing.T) {
	dir := t.TempDir()
	path := sqlFiles(t, dir)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ from, to, want string }{
		{"shared.Count->count", "shared.Count", "grammar and host fields differ"},
		{"shared.Count->count", "(shared.Count->count)?", "expected required, got optional"},
		{"shared.Count->count", "shared.Count->count shared.Count->count", "expected required, got list"},
		{"shared.Count->count", "WithTies->count", "expected operand Count"},
	} {
		put(t, dir, "top.prosa", strings.Replace(string(original), mutation.from, mutation.to, 1))
		b := sqlBindings("Prosa")
		_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
		if err == nil || !strings.Contains(err.Error(), mutation.want) {
			t.Fatalf("%s: %v", mutation.to, err)
		}
	}
	// Count is now inactive, but an unused entry declaration reaches it. Selection
	// cannot bypass its imported token-consumption invariant.
	put(t, dir, "shared/count.prosa", "node Count = Number?\n")
	put(t, dir, "top.prosa", "language TSQLTop\nimport \"shared/count.prosa\" as shared\nroot Top = TopKeyword\nnode Unused = shared.Count\n")
	b := sqlBindings("Prosa")
	delete(b.Rules, "WithTies")
	b.Rules["Top"] = RuleBinding{}
	b.Rules["Unused"] = RuleBinding{}
	_, err = Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b, EntryRule: "Top"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || d.Line != 1 || string(d.Span.Source) != filepath.Join(dir, "shared/count.prosa") || !strings.Contains(d.Message, "exactly one Number") {
		t.Fatal(err)
	}
}
func TestRelocatedGeneration(t *testing.T) {
	b := sqlBindings("Prosa")
	a := emit(t, compile(t, sqlFiles(t, t.TempDir()), "", b), Options{Package: "generated", Bindings: b})
	c := emit(t, compile(t, sqlFiles(t, t.TempDir()), "", b), Options{Package: "generated", Bindings: b})
	if string(a) != string(c) {
		t.Fatal("absolute input paths affected generated output")
	}
}

func TestTransparentHostCaptureCardinality(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "pair.prosa", "language Pair\nnode Pair = Number Number\nroot File = Pair->pair\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Pair": {}, "File": {Fields: map[string]Field{"pair": {"Pair", "required"}}}}}
	_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	if err == nil || !strings.Contains(err.Error(), "exactly one direct") {
		t.Fatal("transparent host capture must not conceal multiple outputs", err)
	}
}

func TestTransparentCaptureBoundaryDiagnostic(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "capture.prosa", "language Capture\nnode Inner = Number->item\nroot File = Inner Number->item\n")
	b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Inner": {Fields: map[string]Field{"item": {"Number", "required"}}}, "File": {Slot: `"file"`, Kind: `"File"`, Fields: map[string]Field{"item": {"Number", "required"}}}}}
	_, err := Generate(compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	var d *f.Diagnostic
	if !errors.As(err, &d) || d.Line != 2 || !strings.Contains(d.Message, "captures in transparent host rule Inner") {
		t.Fatal(err)
	}
}
func TestHostOperandDefiningModuleScope(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "count.prosa", "node Count = Number->item\n")
	b := &Bindings{Prefix: "Host", Imports: map[string]string{"tree": "github.com/xiam/leafkit/tree"}, Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}, "Other": {Kind: "token", Rule: `p.Tok(p.Kind("Other"))`}}, Rules: map[string]RuleBinding{
		"Count":  {Slot: `"count"`, Kind: `tree.Kind("Count")`, Fields: map[string]Field{"item": {"Number", "required"}}, ExactToken: "Number"},
		"Number": {}, "File": {Slot: `"file"`, Kind: `tree.Kind("File")`},
	}}
	path := put(t, dir, "root.prosa", "language Counts\nimport \"count.prosa\" as count\nnode Number = Other\nroot File = count.Count\n")
	first := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	put(t, dir, "root.prosa", "language Counts\nimport \"count.prosa\" as count\nnode Unrelated = Other\nroot File = count.Count\n")
	delete(b.Rules, "Number")
	b.Rules["Unrelated"] = RuleBinding{}
	second := emit(t, compile(t, path, "", b), Options{Package: "generated", Bindings: b})
	if string(first) != string(second) {
		t.Fatal("unrelated entry name changed imported external binding")
	}
	lexer := put(t, dir, "lexer.prosa", "language Lex\ntoken Number = [0-9]+\nroot File = Number\n")
	lc := emit(t, compile(t, lexer, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"host.go": string(first), "lexer.go": string(lc), "host_test.go": `package generated
import("testing";p "github.com/xiam/leafkit/parser")
func TestHost(t *testing.T){ts,err:=Tokens("input","12");if err!=nil{t.Fatal(err)};engine,err:=p.Configure(p.Grammar{Start:"host",Rules:map[string]p.Rule{"host":HostFile()}},Builders(),p.Limits{});if err!=nil{t.Fatal(err)};root,_,err:=engine.Start(&tokenSource{"input",ts,2},"").Run();if err!=nil{t.Fatal(err)};if root.Children[0].Children[0].Fields["item"][0].Token.Kind!="Number"{t.Fatal(root)}}
`})
}
func TestResolvedExternalBindingsCheckedByGenerate(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "count.prosa", "node Count = Number Missing\n")
	p, err := f.CompileFragment(path, "Count", map[string]string{"Number": "token", "Missing": "token"})
	if err != nil {
		t.Fatal(err)
	}
	for _, mismatch := range []bool{false, true} {
		b := &Bindings{Operands: map[string]Operand{"Number": {Kind: "token", Rule: `p.Tok(p.Kind("Number"))`}}, Rules: map[string]RuleBinding{"Count": {}}}
		want := "missing host operand binding Missing"
		if mismatch {
			b.Operands["Missing"] = Operand{Kind: "node", Rule: `p.Ref("missing")`}
			want = "incompatible host operand Missing: resolved token, bound node"
		}
		_, err := Generate(p, Options{Package: "generated", Bindings: b})
		var d *f.Diagnostic
		if !errors.As(err, &d) || d.Line != 1 || d.Span.Start != 20 || !strings.Contains(d.Message, want) {
			t.Fatalf("mismatch=%v: %#v %v", mismatch, d, err)
		}
	}
}
func TestByteScanCompositionDiagnostic(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "digits.prosa", "pattern Digits = ([0-9]{256}){256}\n")
	path := put(t, dir, "entry.prosa", "language Digits\nimport \"digits.prosa\" as digits\ntoken Digits = digits.Digits\nroot File = Digits\n")
	_, err := Generate(compile(t, path, "", nil), Options{Package: "generated"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || d.Line != 1 || string(d.Span.Source) != filepath.Join(dir, "digits.prosa") || !strings.Contains(d.Message, "65536 instructions") {
		t.Fatalf("%#v %v", d, err)
	}
}
func TestUnknownTokenKind(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "unknown.prosa", "language Unknown\ntoken UNKNOWN = \"x\"\nroot File = UNKNOWN->value\n")
	code := emit(t, compile(t, path, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package generated
import "testing"
func TestUnknown(t *testing.T){root,err:=Parse("input","x");if err!=nil{t.Fatal(err)};if root.Fields["value"][0].Token.Kind!="UNKNOWN"{t.Fatal(root)};if _,err:=Parse("input","y");err==nil{t.Fatal("accepted unmatched input")}}
`})
}
func TestRootlessFrontendActivationCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "fragment.prosa", "token Number = [0-9]+\ntoken Space = \" \"+\nnode Count = Number\n")
	p := compile(t, path, "Count", nil)
	if len(p.Tokens) != 2 || !strings.Contains(p.Source(), "token Space") {
		t.Fatal("frontend dropped entry token", p.Source())
	}
	code := emit(t, p, Options{Package: "generated"})
	if strings.Contains(string(code), "ProsaSpace") {
		t.Fatal("backend emitted unrelated token")
	}
}

func TestZeroCountSkipsLexicalConstruction(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "zero.prosa", "language Zero\ntoken Letter = (([0-9]{256}){256}){0} \"x\"\nroot File = Letter->value\n")
	code := emit(t, compile(t, path, "", nil), Options{Package: "generated"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package generated
import "testing"
func TestZero(t *testing.T){root,err:=Parse("input","x");if err!=nil{t.Fatal(err)};if root.Fields["value"][0].Token.Text!="x"{t.Fatal(root)};if _,err:=Parse("input","1x");err==nil{t.Fatal("constructed or consumed a zero-count operand")}}
`})
	// Zero lowering is not a structural-validation escape hatch.
	for _, body := range []string{"Missing{0} \"x\"", "([0-9]{1001}){0} \"x\""} {
		put(t, dir, "zero.prosa", "language Zero\ntoken Letter = "+body+"\nroot File = Letter\n")
		p, err := f.Compile(path, f.Options{})
		if err == nil {
			_, err = Generate(p, Options{Package: "generated"})
		}
		if err == nil {
			t.Fatal("zero count bypassed structural validation", body)
		}
	}
}

func TestSkipTriviaRuntimeAndSpans(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "skips.prosa", `language Skips
skip WS = [" " | "\t" | "\r" | "\n"]+
skip LineComment = "//" [^("\r" | "\n")]*
token Ident = [a-z]+
token Number = [0-9]+
node Pair = Ident->key "=" Number->val
root File = Pair->items ("," Pair->items)*
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "skips"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package skips
import "testing"
func TestSkips(t *testing.T) {
	// Include multi-byte UTF-8 characters inside skipped comments to verify exact byte spans.
	input := "  // café\n  foo = 12 , // résumé\n  bar = 34  "
	toks, err := Tokens("in", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(toks) != 7 {
		t.Fatalf("expected 7 significant tokens (no skips), got %d: %#v", len(toks), toks)
	}
	for _, tok := range toks {
		if got := input[tok.Span.Start:tok.Span.End]; got != tok.Text {
			t.Fatalf("span mismatch for %q: input[%d:%d]=%q", tok.Text, tok.Span.Start, tok.Span.End, got)
		}
	}
	root, err := Parse("in", input)
	if err != nil {
		t.Fatal(err)
	}
	items := root.Fields["items"]
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	first := items[0].Node
	second := items[1].Node
	if first.Fields["key"][0].Token.Text != "foo" || first.Fields["val"][0].Token.Text != "12" {
		t.Fatalf("unexpected first pair: %#v", first)
	}
	if second.Fields["key"][0].Token.Text != "bar" || second.Fields["val"][0].Token.Text != "34" {
		t.Fatalf("unexpected second pair: %#v", second)
	}
	if got := input[second.Fields["key"][0].Token.Span.Start:second.Fields["key"][0].Token.Span.End]; got != "bar" {
		t.Fatalf("wrong UTF-8 adjusted span for bar: %q", got)
	}
	if _, err := Parse("in", "   // only comment\n"); err == nil {
		t.Fatal("accepted trivia-only input")
	}
}
`})

	// Standalone rootless -select on a node grammar still activates entry skip rules.
	frag := put(t, dir, "frag.prosa", `skip WS = " "+
token Ident = [a-z]+
node Pair = Ident->a Ident->b
`)
	fragCode := emit(t, compile(t, frag, "Pair", nil), Options{Package: "frag"})
	runGenerated(t, map[string]string{"parser.go": string(fragCode), "parser_test.go": `package frag
import "testing"
func TestFragSkip(t *testing.T) {
	root, err := Parse("in", "  alpha   beta ")
	if err != nil {
		t.Fatal(err)
	}
	if root.Fields["a"][0].Token.Text != "alpha" || root.Fields["b"][0].Token.Text != "beta" {
		t.Fatalf("unexpected frag root: %#v", root)
	}
}
`})
}

func TestSkipTriviaTieBreakingAndErrors(t *testing.T) {
	dir := t.TempDir()
	// Written-order tie-breaking: token Space before skip WS wins 1-space tie; 2 spaces skipped by maximal munch.
	path := put(t, dir, "tie.prosa", `language Tie
token Space = " "
skip WS = " "+
token Word = [a-z]+
root File = Word Space Word
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "tie"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package tie
import "testing"
func TestTie(t *testing.T) {
	// Leading "  " (len 2) is skipped by WS; single " " between a and b matches Space (declared before WS).
	toks, err := Tokens("in", "  a b  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(toks) != 3 || toks[0].Kind != "Word" || toks[1].Kind != "Space" || toks[2].Kind != "Word" {
		t.Fatalf("unexpected tokens: %#v", toks)
	}
	if _, err := Parse("in", "  a b  "); err != nil {
		t.Fatal(err)
	}
}
`})

	// Host mode rejects skip declarations explicitly.
	hostPath := put(t, dir, "host_skip.prosa", "skip WS = \" \"+\nnode Entry = \"x\"\n")
	b := &Bindings{Rules: map[string]RuleBinding{"Entry": {}}}
	if _, err := Generate(compile(t, hostPath, "Entry", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "unsupported lexical declaration in host mode") {
		t.Fatalf("expected host mode skip rejection, got %v", err)
	}

	// ByteScan composition limit applies to skip declarations too.
	hugeSkip := put(t, dir, "huge_skip.prosa", "language Huge\nskip WS = ([0-9]{256}){256}\nroot File = \"x\"\n")
	_, err := Generate(compile(t, hugeSkip, "", nil), Options{Package: "generated"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || d.Line != 2 || !strings.Contains(d.Message, "65536 instructions") {
		t.Fatalf("expected ByteScan limit diagnostic on skip, got %v", err)
	}
}

func TestStandaloneRecursionRuntimeAndErrors(t *testing.T) {
	dir := t.TempDir()
	// Direct and mutual consuming recursion in standalone mode with skip trivia and both token + literal progress.
	path := put(t, dir, "expr.prosa", `language Expr
skip WS = [" " | "\t" | "\n"]+
token Ident = [a-z]+
node Call = Ident->fn "(" (Expr->args ("," Expr->args)*)? ")"
node Group = "(" Expr->inner ")"
node List = Ident->head List->tail | Ident->head
node Expr = Call | Group | Ident
root Program = Expr->value ";" List->list
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "expr", ChoicePolicy: "longest"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package expr
import "testing"
func TestStandaloneRecursion(t *testing.T) {
	root, err := Parse("in", "f(g(x), (y)) ; a b c")
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Fields["value"]) != 1 || len(root.Fields["list"]) != 1 {
		t.Fatalf("unexpected root fields: %#v", root.Fields)
	}
	// Verify right-recursive token-progress list parsed all 3 identifiers.
	list := root.Fields["list"][0].Node
	var ids []string
	for list != nil {
		ids = append(ids, list.Fields["head"][0].Token.Text)
		if tail := list.Fields["tail"]; len(tail) == 1 {
			list = tail[0].Node
		} else {
			list = nil
		}
	}
	if len(ids) != 3 || ids[0] != "a" || ids[1] != "b" || ids[2] != "c" {
		t.Fatalf("unexpected list items: %v", ids)
	}
}
`})

	// Standalone rootless -select mutual recursion.
	mutual := put(t, dir, "mutual.prosa", `skip WS = " "+
token Ident = [a-z]+
node A = "(" B ")" | Ident
node B = "[" A "]" | Ident
`)
	mutualCode := emit(t, compile(t, mutual, "A", nil), Options{Package: "mutual"})
	runGenerated(t, map[string]string{"parser.go": string(mutualCode), "parser_test.go": `package mutual
import "testing"
func TestMutualStandalone(t *testing.T) {
	for _, in := range []string{"x", "( [ ( x ) ] )"} {
		if _, err := Parse("in", in); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
	}
	if _, err := Parse("in", "( [ x ) ]"); err == nil {
		t.Fatal("accepted mismatched brackets")
	}
}
`})

	// Recursive root declaration in standalone mode.
	recRoot := put(t, dir, "rec_root.prosa", "language Rec\ntoken Ident = [a-z]+\nroot Expr = \"(\" Expr \")\" | Ident\n")
	recRootCode := emit(t, compile(t, recRoot, "", nil), Options{Package: "recroot"})
	runGenerated(t, map[string]string{"parser.go": string(recRootCode), "parser_test.go": `package recroot
import "testing"
func TestRecRoot(t *testing.T) {
	if _, err := Parse("in", "((x))"); err != nil {
		t.Fatal(err)
	}
}
`})

	// Invalid standalone recursions fail with defining-file diagnostics.
	for _, tc := range []struct {
		name, src, want string
		line            int
	}{
		{"direct-left", "language X\ntoken A = \"a\"\nroot R = R | A\n", "zero-progress", 3},
		{"indirect-left", "language X\ntoken A = \"a\"\nnode B = C\nnode C = B | A\nroot R = B\n", "zero-progress", 3},
		{"nullable-prefix", "language X\ntoken A = \"a\"\nroot R = A? R | A\n", "zero-progress", 3},
		{"nullable-token-prefix", "language X\ntoken Empty = [a-z]*\nroot R = Empty R | \"x\"\n", "zero-progress", 3},
		{"empty-literal-token-prefix", "language X\ntoken Empty = \"\"\nroot R = Empty R | \"x\"\n", "zero-progress", 3},
		{"lexical-class-cycle", "language X\nclass C = @C\nroot R = \"x\"\n", "unsupported recursive lexical", 2},
		{"lexical-pattern-cycle", "language X\npattern P = P \"a\"\nroot R = \"x\"\n", "unsupported recursive lexical", 2},
		{"lexical-token-cycle", "language X\npattern P = \"a\" Q\npattern Q = P\ntoken T = P\nroot R = T\n", "unsupported recursive lexical", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := put(t, dir, tc.name+".prosa", tc.src)
			_, err := Generate(compile(t, p, "", nil), Options{Package: "generated"})
			var d *f.Diagnostic
			if !errors.As(err, &d) || !strings.Contains(d.Message, tc.want) || d.Line != tc.line {
				t.Fatalf("wanted line %d %q, got %#v (%v)", tc.line, tc.want, d, err)
			}
		})
	}
}

func TestChoicePolicyLongestAndCompatibility(t *testing.T) {
	dir := t.TempDir()
	// Prefix-sharing alternatives: First (default lookahead 1) commits to shorter prefix and fails on "a b c"; Longest succeeds.
	path := put(t, dir, "prefix.prosa", `language Prefix
skip WS = " "+
root Stmt = "a" "b" | "a" "b" "c"
`)
	firstCode := emit(t, compile(t, path, "", nil), Options{Package: "firstpkg"})
	explicitFirstCode := emit(t, compile(t, path, "", nil), Options{Package: "firstpkg", ChoicePolicy: "first"})
	if string(firstCode) != string(explicitFirstCode) {
		t.Fatal("default and explicit first choice policy outputs differ")
	}
	if !strings.Contains(string(firstCode), "Policy: p.First") {
		t.Fatalf("expected p.First in default output:\n%s", firstCode)
	}
	longestCode := emit(t, compile(t, path, "", nil), Options{Package: "longestpkg", ChoicePolicy: "longest"})
	if !strings.Contains(string(longestCode), "Policy: p.Longest") {
		t.Fatalf("expected p.Longest in longest output:\n%s", longestCode)
	}
	runGenerated(t, map[string]string{"parser.go": string(firstCode), "parser_test.go": `package firstpkg
import "testing"
func TestFirstFailsSharedPrefix(t *testing.T) {
	if _, err := Parse("in", "a b"); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("in", "a b c"); err == nil {
		t.Fatal("expected p.First lookahead-1 to commit prematurely on shared prefix")
	}
}
`})
	runGenerated(t, map[string]string{"parser.go": string(longestCode), "parser_test.go": `package longestpkg
import "testing"
func TestLongestResolvesSharedPrefix(t *testing.T) {
	for _, in := range []string{"a b", "a b c"} {
		if _, err := Parse("in", in); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
	}
}
`})

	// Host RuleBinding.ChoicePolicy overrides Options.ChoicePolicy per rule.
	hostPath := put(t, dir, "host_choice.prosa", `node Short = "a" "b" | "a" "b" "c"
node Long = "a" "b" | "a" "b" "c"
node Entry = Short | Long
`)
	b := &Bindings{Rules: map[string]RuleBinding{
		"Short": {ChoicePolicy: "first"},
		"Long":  {ChoicePolicy: "longest"},
		"Entry": {},
	}}
	hostCode := emit(t, compile(t, hostPath, "Entry", b), Options{Package: "hostchoice", Bindings: b, ChoicePolicy: "longest"})
	if !strings.Contains(string(hostCode), "func ProsaShort() p.Rule {\n\treturn p.Choose(p.ChoiceSpec{Policy: p.First") {
		t.Fatalf("expected Short to override to p.First:\n%s", hostCode)
	}
	if !strings.Contains(string(hostCode), "func ProsaLong() p.Rule {\n\treturn p.Choose(p.ChoiceSpec{Policy: p.Longest") {
		t.Fatalf("expected Long to use p.Longest:\n%s", hostCode)
	}

	// Invalid policy values fail cleanly (and BindingError for rule choicePolicy).
	if _, err := Generate(compile(t, path, "", nil), Options{Package: "p", ChoicePolicy: "all"}); err == nil || !strings.Contains(err.Error(), "invalid choice policy") {
		t.Fatalf("expected invalid choice policy error, got %v", err)
	}
	badB := &Bindings{Rules: map[string]RuleBinding{"Short": {ChoicePolicy: "bogus"}, "Long": {}, "Entry": {}}}
	_, err := Generate(compile(t, hostPath, "Entry", badB), Options{Package: "p", Bindings: badB})
	var bindErr *BindingError
	if !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "invalid choice policy") {
		t.Fatalf("expected BindingError for invalid rule choicePolicy, got %v", err)
	}
}
