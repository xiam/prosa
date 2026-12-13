package gogen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	f "github.com/xiam/prosa/fragments"
)

func callBindings(t *testing.T) *Bindings {
	t.Helper()
	file, err := os.Open("../examples/calls/call.bindings.json")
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
func TestRecursiveCalls(t *testing.T) {
	b := callBindings(t)
	code := emit(t, compile(t, "../examples/calls/call.prosa", "FunctionCall", b), Options{Package: "main", Bindings: b})
	// Exercise the actual CLI and compile its bytes, as a consumer does.
	out := filepath.Join(t.TempDir(), "rules.go")
	cmd := exec.Command("go", "run", "../cmd/prosa", "generate-go", "-in", "../examples/calls/call.prosa", "-select", "FunctionCall", "-bindings", "../examples/calls/call.bindings.json", "-package", "main", "-out", out)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("CLI: %v\n%s", err, output)
	}
	cliCode, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(cliCode) != string(code) {
		t.Fatal("CLI and API generated different rules")
	}
	host, err := os.ReadFile("../examples/calls/main.go")
	if err != nil {
		t.Fatal(err)
	}
	tests, err := os.ReadFile("testdata/recursion/host_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	runGenerated(t, map[string]string{"rules.go": string(cliCode), "main.go": string(host), "host_test.go": string(tests)})
}
func TestRecursiveProgressAndBindings(t *testing.T) {
	for _, tc := range []struct {
		name, source, want   string
		override, parameters bool
	}{
		{name: "direct", source: `node A = A | Scalar`, want: "zero-progress"},
		{name: "indirect", source: "node A = B\nnode B = A | Scalar", want: "zero-progress"},
		{name: "nullable-prefix", source: `node A = "("? A | Scalar`, want: "zero-progress"},
		{name: "nullable-reference", source: "node A = B A | Scalar\nnode B = \"(\"?", want: "zero-progress"},
		{name: "overridden-prefix", source: `node A = "(" A | Scalar`, override: true, want: "zero-progress"},
		{name: "opaque-token-prefix", source: `node A = Name A | Scalar`, want: "zero-progress"},
		{name: "opaque-node-prefix", source: `node A = Scalar A | Scalar`, want: "zero-progress"},
		{name: "default-literal", source: `node A = "(" A ")" | Scalar`},
		{name: "mutual-consuming-edge", source: "node A = B | Scalar\nnode B = \"(\" A \")\""},
		{name: "dead-zero-count", source: `node A = A{0} Scalar`},
		{name: "reachable-after-zero-count", source: `node A = "("{0} A | Scalar`, want: "zero-progress"},
		{name: "recursive-parameters", source: `node A = "(" A ")" | Scalar`, parameters: true, want: "recursive parameters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := put(t, dir, "test.prosa", tc.source+"\n")
			b := &Bindings{Operands: map[string]Operand{"Scalar": {Kind: "node", Rule: `p.Make("scalar","scalar",p.Tok(p.Kind("name")))`}, "Name": {Kind: "token", Rule: `p.Opt(p.Tok(p.Kind("name")))`}}, Rules: map[string]RuleBinding{"A": {}, "B": {}}}
			if !strings.Contains(tc.source, "node B") {
				delete(b.Rules, "B")
			}
			if tc.override {
				b.Literals = map[string]string{"(": `p.Opt(p.Tok(p.Word("(")))`}
			}
			if tc.parameters {
				b.Rules["A"] = RuleBinding{Parameters: []Parameter{{"inherited", "p.Rule"}}, Arguments: []string{"p.Opt(inherited)"}}
			}
			_, err := Generate(compile(t, path, "A", b), Options{Package: "generated", Bindings: b})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var d *f.Diagnostic
			if !errors.As(err, &d) || !strings.Contains(d.Message, tc.want) || d.Line != 1 || string(d.Span.Source) != path {
				t.Fatalf("diagnostic %#v: %v", d, err)
			}
		})
	}
}
func TestChoiceCaptureAllowedKinds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		operands []string
		bare     bool
		want     string
	}{
		{"correct", []string{"FunctionCall", "Scalar"}, false, ""},
		{"missing-kind", []string{"FunctionCall"}, false, "incompatible capture"},
		{"unknown-kind", []string{"FunctionCall", "Missing"}, false, "incompatible capture"},
		{"duplicate-kind", []string{"Scalar", "Scalar"}, false, "incompatible capture"},
		{"bare-call", []string{"FunctionCall", "Scalar"}, true, "must be directly captured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			source, err := os.ReadFile("../examples/calls/call.prosa")
			if err != nil {
				t.Fatal(err)
			}
			if tc.bare {
				source = []byte(strings.Replace(string(source), `CallName->name "("`, `CallName->name "(" FunctionCall?`, 1))
			}
			path := put(t, dir, "call.prosa", string(source))
			b := callBindings(t)
			rule := b.Rules["FunctionCall"]
			rule.FieldOperands["arguments"] = tc.operands
			b.Rules["FunctionCall"] = rule
			_, err = Generate(compile(t, path, "FunctionCall", b), Options{Package: "main", Bindings: b})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}
func TestMutualRecursiveRuntime(t *testing.T) {
	path := "testdata/recursion/mutual.prosa"
	file, err := os.Open("testdata/recursion/mutual.bindings.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	b, err := ReadBindings(file)
	if err != nil {
		t.Fatal(err)
	}
	code := emit(t, compile(t, path, "A", b), Options{Package: "main", Bindings: b})
	host, err := os.ReadFile("../examples/calls/main.go")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the runnable host's scanner/builders, but give its example parse entry
	// a name local to this generated selection.
	host = []byte(strings.ReplaceAll(string(host), "ProsaFunctionCall()", "ProsaA()"))
	runGenerated(t, map[string]string{"rules.go": string(code), "main.go": string(host), "mutual_test.go": `package main
import("testing";p "github.com/xiam/leafkit/parser")
func TestMutual(t *testing.T) {
 rules:=map[string]p.Rule{"entry":ProsaA()};if err:=ProsaRegisterRules(rules);err!=nil{t.Fatal(err)}
 engine,err:=p.Configure(p.Grammar{Start:"entry",Rules:rules},builders(),p.Limits{});if err!=nil{t.Fatal(err)}
 for _,input:=range []string{"x","(x)","((x))"}{file,_,err:=engine.Start(source(input),"").Run();if err!=nil{t.Fatal(input,err)};child,ok:=file.Child(0);if !ok{t.Fatal(file)};scalar,ok:=child.(*Scalar);if !ok||scalar.Token.Text!="x"{t.Fatalf("%T %#v",child,child)}}
}
`})
}

func TestRecursiveAnalysesTerminate(t *testing.T) {
	for _, mode := range []string{"exact", "required", "transparent"} {
		t.Run(mode, func(t *testing.T) {
			source := `node A = "(" A ")" | Name` + "\n"
			b := &Bindings{Operands: map[string]Operand{"Name": {Kind: "token", Rule: `p.Tok(p.Kind("name"))`}}, Rules: map[string]RuleBinding{"A": {}}}
			r := b.Rules["A"]
			switch mode {
			case "exact":
				r.ExactToken = "Name"
			case "required":
				r.RequiredTokens = []string{"Name"}
			case "transparent":
				source += "node Container = A->value\n"
				b.Rules["Container"] = RuleBinding{Slot: `"container"`, Kind: `"container"`, Fields: map[string]Field{"value": {Operand: "A", Shape: "required"}}}
			}
			b.Rules["A"] = r
			path := put(t, t.TempDir(), "test.prosa", source)
			_, err := Generate(compile(t, path, "A", b), Options{Package: "generated", Bindings: b})
			if err == nil {
				t.Fatal("conservative analysis unexpectedly proved recursive invariant")
			}
		})
	}
}

func TestParameterizedEntryWithRecursiveDependency(t *testing.T) {
	path := put(t, t.TempDir(), "entry.prosa", "node Entry = Before A\nnode A = \"(\" A \")\" | Scalar\n")
	b := callBindings(t)
	b.Operands["Before"] = Operand{Kind: "token", Rule: "inherited"}
	b.Rules = map[string]RuleBinding{"Entry": {Parameters: []Parameter{{"inherited", "p.Rule"}}, Arguments: []string{"inherited"}}, "A": {}}
	code := emit(t, compile(t, path, "Entry", b), Options{Package: "main", Bindings: b})
	host, err := os.ReadFile("../examples/calls/main.go")
	if err != nil {
		t.Fatal(err)
	}
	// The sample's ordinary parse helper is unused for this acyclic entry test.
	start := strings.Index(string(host), "func parse(")
	host = append(host[:start], []byte("func main() {}\n")...)
	host = []byte(strings.Replace(string(host), "\t\"os\"\n", "", 1))
	runGenerated(t, map[string]string{"rules.go": string(code), "main.go": string(host), "entry_test.go": `package main
import("testing";p "github.com/xiam/leafkit/parser")
func TestEntry(t *testing.T) {
 entry:=ProsaEntry(p.Drop(p.Tok(p.Word("prefix"))))
 rules:=map[string]p.Rule{}
 if err:=ProsaRegisterRules(rules,entry);err!=nil{t.Fatal(err)}
 if len(rules)!=2{t.Fatal(rules)}
 engine,err:=p.Configure(p.Grammar{Start:"ProsaEntry",Rules:rules},builders(),p.Limits{});if err!=nil{t.Fatal(err)}
 file,_,err:=engine.Start(source("prefix ((x))"),"").Run();if err!=nil{t.Fatal(err)}
 child,_:=file.Child(0);if scalar,ok:=child.(*Scalar);!ok||scalar.Token.Text!="x"{t.Fatalf("%T %#v",child,child)}
 // A collision on either registered rule leaves the entire table untouched.
 rules=map[string]p.Rule{"ProsaA":p.Tok(p.Word("host"))}
 if err:=ProsaRegisterRules(rules,entry);err==nil||len(rules)!=1{t.Fatal(err,rules)}
}
`})
}

func TestDeadChoiceCaptureOperands(t *testing.T) {
	original, err := os.ReadFile("../examples/calls/call.prosa")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"inside", "around", "both"} {
		t.Run(mode, func(t *testing.T) {
			source := string(original)
			if mode != "around" {
				source = strings.ReplaceAll(source, "FunctionCall | Scalar", "FunctionCall | Scalar Dead{0}")
			}
			if mode != "inside" {
				source = strings.Replace(source, `    ")"`, "    (Dead->arguments){0}\n"+`    ")"`, 1)
			}
			path := put(t, t.TempDir(), "call.prosa", source)
			b := callBindings(t)
			b.Operands["Dead"] = Operand{Kind: "node", Rule: `p.Make("dead","dead",p.Tok(p.Kind("dead")))`}
			code := emit(t, compile(t, path, "FunctionCall", b), Options{Package: "main", Bindings: b})
			host, err := os.ReadFile("../examples/calls/main.go")
			if err != nil {
				t.Fatal(err)
			}
			tests, err := os.ReadFile("testdata/recursion/host_test.go.txt")
			if err != nil {
				t.Fatal(err)
			}
			runGenerated(t, map[string]string{"rules.go": string(code), "main.go": string(host), "host_test.go": string(tests)})
			r := b.Rules["FunctionCall"]
			r.FieldOperands["arguments"] = []string{"FunctionCall", "Scalar", "Dead"}
			b.Rules["FunctionCall"] = r
			if _, err := Generate(compile(t, path, "FunctionCall", b), Options{Package: "main", Bindings: b}); err == nil || !strings.Contains(err.Error(), "incompatible capture") {
				t.Fatal("accepted impossible kind", err)
			}
			r.FieldOperands["arguments"] = []string{"FunctionCall", "Scalar"}
			b.Rules["FunctionCall"] = r
			invalid := strings.ReplaceAll(source, "Dead{0}", "(Dead{1001}){0}")
			invalid = strings.ReplaceAll(invalid, "(Dead->arguments){0}", "((Dead->arguments){1001}){0}")
			put(t, filepath.Dir(path), "call.prosa", invalid)
			if _, err := Generate(compile(t, path, "FunctionCall", b), Options{Package: "main", Bindings: b}); err == nil || !strings.Contains(err.Error(), "exact count") {
				t.Fatal("dead term escaped structure validation", err)
			}
		})
	}
}

func TestRecursiveSharedAlternativesBounded(t *testing.T) {
	const count = 30
	var source strings.Builder
	source.WriteString("node Entry = A0+\n")
	b := &Bindings{Rules: map[string]RuleBinding{"Entry": {}}}
	for i := 0; i < count; i++ {
		fmt.Fprintf(&source, "node A%d = \"(\" A%d \")\" | \"[\" A%d \"]\" | \"x\"\n", i, (i+1)%count, (i+1)%count)
		b.Rules[fmt.Sprintf("A%d", i)] = RuleBinding{}
	}
	path := put(t, t.TempDir(), "ring.prosa", source.String())
	program := compile(t, path, "Entry", b)
	finished := make(chan error, 1)
	go func() { _, err := Generate(program, Options{Package: "generated", Bindings: b}); finished <- err }()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shared recursive analysis exceeded bounded probe")
	}
}

func TestAcyclicPredeclaredImportAlias(t *testing.T) {
	for _, alias := range []string{"string", "error", "nil", "ProsaRegisterRules", "CustomRegisterRules"} {
		t.Run(alias, func(t *testing.T) {
			path := put(t, t.TempDir(), "entry.prosa", `node Entry = "x"`+"\n")
			prefix := "Prosa"
			if alias == "CustomRegisterRules" {
				prefix = "Custom"
			}
			b := &Bindings{Prefix: prefix, Imports: map[string]string{alias: "strings"}, Rules: map[string]RuleBinding{"Entry": {Guard: `func(p.View)bool{return ` + alias + `.HasPrefix("x","x")}`}}}
			code := emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b})
			runGenerated(t, map[string]string{"rules.go": string(code)})
		})
	}
}

func TestLegacyDeadCaptureField(t *testing.T) {
	path := put(t, t.TempDir(), "entry.prosa", `node Entry = (Scalar->value){0} "x"`+"\n")
	b := &Bindings{Operands: map[string]Operand{"Scalar": {Kind: "node", Rule: `p.Make("scalar","scalar",p.Tok(p.Kind("name")))`}}, Rules: map[string]RuleBinding{"Entry": {Slot: `"entry"`, Kind: `"entry"`, Fields: map[string]Field{"value": {"Scalar", "optional"}}, RequireDirectCaptures: []string{"Scalar"}}}}
	emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b})
}

func TestDeadCaptureEnclosingQuantifiers(t *testing.T) {
	files := map[string]string{}
	for index, quantifier := range []string{"*", "+", "?", "{0}", "{1}", "{2}"} {
		dir := t.TempDir()
		path := put(t, dir, "entry.prosa", `node Entry = ((Scalar->value){0} "x")`+quantifier+"\n")
		shape := "optional"
		if quantifier == "*" || quantifier == "+" {
			shape = "list"
		}
		prefix := fmt.Sprintf("Legacy%d", index)
		b := &Bindings{Prefix: prefix, Operands: map[string]Operand{"Scalar": {Kind: "node", Rule: `p.Make("scalar","scalar",p.Tok(p.Word("s")))`}}, Rules: map[string]RuleBinding{"Entry": {Slot: `"entry"`, Kind: `"entry"`, Fields: map[string]Field{"value": {"Scalar", shape}}, RequireDirectCaptures: []string{"Scalar"}}}}
		files[prefix+".go"] = string(emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b}))
		source := `node Entry = (A | B)->value ((Dead->value){0} "x")` + quantifier + "\n"
		put(t, dir, "entry.prosa", source)
		prefix = fmt.Sprintf("Live%d", index)
		b.Prefix = prefix
		b.Operands = map[string]Operand{"A": {Kind: "node", Rule: `p.Make("a","a",p.Tok(p.Word("a")))`}, "B": {Kind: "node", Rule: `p.Make("b","b",p.Tok(p.Word("b")))`}, "Dead": {Kind: "node", Rule: `p.Make("dead","dead",p.Tok(p.Word("d")))`}}
		b.Rules["Entry"] = RuleBinding{Slot: `"entry"`, Kind: `"entry"`, Fields: map[string]Field{"value": {Shape: "required"}}, FieldOperands: map[string][]string{"value": {"A", "B"}}, RequireDirectCaptures: []string{"A", "B"}}
		files[prefix+".go"] = string(emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b}))
		rule := b.Rules["Entry"]
		rule.FieldOperands["value"] = []string{"A", "B", "Dead"}
		b.Rules["Entry"] = rule
		if _, err := Generate(compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "incompatible capture") {
			t.Fatal("accepted dead identity", quantifier, err)
		}
		rule.FieldOperands["value"] = []string{"A", "B"}
		b.Rules["Entry"] = rule
		put(t, dir, "entry.prosa", strings.Replace(source, "(Dead->value){0}", "((Dead->value){1001}){0}", 1))
		if _, err := Generate(compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "exact count") {
			t.Fatal("dead structure escaped validation", quantifier, err)
		}
	}
	// Compile all generated controls together; prefixes keep their public names distinct.
	runGenerated(t, files)
}

func TestDistinctTokenProofMemory(t *testing.T) {
	const count = 3000
	var source strings.Builder
	b := &Bindings{Operands: map[string]Operand{}, Rules: map[string]RuleBinding{}}
	for i := 0; i < count; i++ {
		name, token := fmt.Sprintf("Rule%d", i), fmt.Sprintf("Tok%d", i)
		fmt.Fprintf(&source, "node %s = %s\n", name, token)
		b.Operands[token] = Operand{Kind: "token", Rule: `p.Tok(p.Kind("` + token + `"))`}
		b.Rules[name] = RuleBinding{ExactToken: token}
	}
	path := put(t, t.TempDir(), "tokens.prosa", source.String())
	program := compile(t, path, "Rule0", b)
	g := &generator{p: program, options: Options{Package: "generated", Bindings: b}, rules: map[f.Identity]RuleBinding{}}
	for i := range program.ValidationDeclarations {
		d := &program.ValidationDeclarations[i]
		g.rules[d.ID] = b.Rules[d.Name]
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := g.validate(); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(g)
	if after.HeapAlloc > before.HeapAlloc+64*1024*1024 {
		t.Fatalf("proofs retained %d extra bytes for %d disconnected declarations", after.HeapAlloc-before.HeapAlloc, count)
	}
}

func TestMixedLiveDeadLegacyBindings(t *testing.T) {
	files := map[string]string{}
	for index, quantifier := range []string{"*", "+", "?", "{0}", "{1}", "{2}"} {
		dir := t.TempDir()
		path := put(t, dir, "entry.prosa", `node Entry = Scalar->value ((Scalar->value){0} "x")`+quantifier+"\n")
		shape := "required"
		if quantifier == "*" || quantifier == "+" {
			shape = "list"
		}
		prefix := fmt.Sprintf("Mixed%d", index)
		b := &Bindings{Prefix: prefix, Operands: map[string]Operand{"Scalar": {Kind: "node", Rule: `p.Make("scalar","scalar",p.Tok(p.Word("s")))`}}, Rules: map[string]RuleBinding{"Entry": {Slot: `"entry"`, Kind: `"entry"`, Fields: map[string]Field{"value": {"Scalar", shape}}, RequireDirectCaptures: []string{"Scalar"}}}}
		legacy := emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b})
		if index == 0 {
			manifest, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			bindingPath := put(t, dir, "bindings.json", string(manifest))
			output := filepath.Join(dir, "rules.go")
			cmd := exec.Command("go", "run", "../cmd/prosa", "generate-go", "-in", path, "-select", "Entry", "-bindings", bindingPath, "-out", output, "-package", "generated")
			if result, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("legacy CLI: %v\n%s", err, result)
			}
			cli, err := os.ReadFile(output)
			if err != nil || string(cli) != string(legacy) {
				t.Fatal("CLI changed legacy rule", err)
			}
			legacy = cli
		}
		files[prefix+".go"] = string(legacy)
		rule := b.Rules["Entry"]
		rule.Fields["value"] = Field{Shape: "required"}
		rule.FieldOperands = map[string][]string{"value": {"Scalar"}}
		b.Rules["Entry"] = rule
		precise := emit(t, compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b})
		if string(legacy) != string(precise) {
			t.Fatal("binding form changed emitted parser", quantifier)
		}
		rule.Fields["value"] = Field{Shape: "list"}
		b.Rules["Entry"] = rule
		if _, err := Generate(compile(t, path, "Entry", b), Options{Package: "generated", Bindings: b}); err == nil || !strings.Contains(err.Error(), "expected list, got required") {
			t.Fatal("explicit set lost live cardinality", quantifier, err)
		}
	}
	runGenerated(t, files)
}

func TestSharedTransparentProofsBounded(t *testing.T) {
	const count = 2000
	var source strings.Builder
	source.WriteString("node Entry = \"x\"\n")
	for i := 0; i < count; i++ {
		target := "Scalar"
		if i+1 < count {
			target = fmt.Sprintf("Alias%d", i+1)
		}
		fmt.Fprintf(&source, "node Alias%d = %s\n", i, target)
	}
	for i := 0; i < count; i++ {
		fmt.Fprintf(&source, "node Wrap%d = Alias0->value\n", i)
	}
	b := &Bindings{Operands: map[string]Operand{"Scalar": {Kind: "node", Rule: `p.Make("scalar","scalar",p.Tok(p.Word("s")))`}}}
	program := compile(t, put(t, t.TempDir(), "shared.prosa", source.String()), "Entry", b)
	var sites []*f.Expr
	for _, d := range program.AllDeclarations {
		walk(d.Expression, func(e *f.Expr) {
			if e.Kind == f.Capture {
				sites = append(sites, e.Children[0])
			}
		})
	}
	g := &generator{p: program, options: Options{Bindings: b}, rules: map[f.Identity]RuleBinding{}}
	finished := make(chan error, 1)
	go func() {
		for _, site := range sites {
			value := g.measure(site, "children", "")
			if value.min != 1 || value.max != 1 {
				finished <- fmt.Errorf("shared proof: %v", value)
				return
			}
		}
		finished <- nil
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shared transparent proofs exceeded bounded probe")
	}
}
