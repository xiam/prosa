package main

import (
	"errors"
	"github.com/xiam/prosa/fragments"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkCommand(t *testing.T) {
	dir := t.TempDir()
	fragment := filepath.Join(dir, "count.prosa")
	entry := filepath.Join(dir, "main.prosa")
	for path, source := range map[string]string{
		fragment: "token Number = [0-9]+\nnode Count = Number->value\n",
		entry:    "language Counts\nimport \"count\"\nroot Counts = count.Count\n",
	} {
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old; r.Close(); w.Close() })
	err = run([]string{"link", entry})
	w.Close()
	os.Stdout = old
	if err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	expected := "language Counts\nroot Counts = Count\ntoken Number = [0-9]+\nnode Count = Number->value\n"
	if string(output) != expected {
		t.Fatalf("link output:\n%s", output)
	}
	for _, args := range [][]string{{"link", fragment}, {"link", entry, "extra"}} {
		if err := run(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if err := os.WriteFile(fragment, []byte("node Count = Missing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"link", entry}); err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatal("missing defining-file diagnostic", err)
	}
}

func TestGenerateGoCommand(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "parser.go")
	args := []string{"generate-go", "-in", "../../examples/assignments/assignments.prosa", "-out", out, "-package", "assignments"}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(out)
	if err != nil || string(first) != string(second) {
		t.Fatal("regeneration differs", err)
	}
	if !strings.Contains(string(first), "func Parse(") || !strings.Contains(string(first), "core.Sequence(") {
		t.Fatal("missing ByteScan/LeafKit implementation")
	}
	for _, args := range [][]string{{"generate-go"}, {"generate-go", "-in", "missing", "-out", out, "-package", "x"}, {"generate-go", "-in", "x", "-out", out, "-package", "x", "-select", "X", "-entry-rule", "Y"}} {
		if err := run(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
}
func TestGenerateGoSQLValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "shared"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top.prosa", "top.bindings.json", "shared/count.prosa"} {
		data, err := os.ReadFile(filepath.Join("../../gogen/testdata/hostbindings", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "top_gen.go")
	args := []string{"generate-go", "-in", filepath.Join(dir, "top.prosa"), "-out", out, "-package", "sql", "-bindings", filepath.Join(dir, "top.bindings.json"), "-entry-rule", "Top"}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	count := filepath.Join(dir, "shared/count.prosa")
	if err := os.WriteFile(count, []byte("node Count = Number?\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil || !strings.Contains(err.Error(), count+":1") || !strings.Contains(err.Error(), "exactly one Number") {
		t.Fatal("missing Count diagnostic", err)
	}
	if err := os.WriteFile(count, []byte("node Count = Number\n"), 0644); err != nil {
		t.Fatal(err)
	}
	top := filepath.Join(dir, "top.prosa")
	source, err := os.ReadFile(top)
	if err != nil {
		t.Fatal(err)
	}
	source = []byte(strings.Replace(string(source), "WithKeyword TiesKeyword", "WithKeyword TiesKeyword | WithKeyword", 1))
	if err := os.WriteFile(top, source, 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil || !strings.Contains(err.Error(), top+":3") || !strings.Contains(err.Error(), "every successful branch") {
		t.Fatal("missing WithTies diagnostic", err)
	}
	after, err := os.ReadFile(out)
	if err != nil || string(before) != string(after) {
		t.Fatal("failed validation modified output", err)
	}
	// The same CLI supports a selected rootless rule with a smaller binding map.
	binding := `{"operands":{"Number":{"kind":"token","rule":"p.Tok(p.Kind(\"Number\"))"}},"rules":{"Count":{"exactToken":"Number"}}}`
	bindingPath := filepath.Join(dir, "count.json")
	if err := os.WriteFile(bindingPath, []byte(binding), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"generate-go", "-in", count, "-out", out, "-package", "sql", "-select", "Count", "-bindings", bindingPath}); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateGoComposedLexicalLimitPreservesOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "digits.prosa")
	out := filepath.Join(dir, "parser.go")
	if err := os.WriteFile(input, []byte("language Digits\ntoken Digits = ([0-9]{256}){256}\nroot File = Digits\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("existing output\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"generate-go", "-in", input, "-out", out, "-package", "digits"})
	if err == nil || !strings.Contains(err.Error(), input+":2") || !strings.Contains(err.Error(), "65536 instructions") {
		t.Fatal(err)
	}
	got, e := os.ReadFile(out)
	if e != nil || string(got) != "existing output\n" {
		t.Fatal("failed generation replaced output", e)
	}
}

func TestGenerateGoZeroCountLexicalOperand(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "zero.prosa")
	out := filepath.Join(dir, "parser.go")
	if err := os.WriteFile(input, []byte("language Zero\ntoken Letter = (([0-9]{256}){256}){0} \"x\"\nroot File = Letter\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"generate-go", "-in", input, "-out", out, "-package", "zero"}); err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(code), "core.Sequence(prosaEmptyLex(), core.Literal(\"x\"))") {
		t.Fatal("zero operand not eliminated", err)
	}
}

func TestGenerateGoDirectCapturePreservesOutput(t *testing.T) {
	for _, fixture := range []string{"top", "limit"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "shared"), 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{fixture + ".prosa", fixture + ".bindings.json", "shared/count.prosa"} {
				data, err := os.ReadFile(filepath.Join("../../gogen/testdata/hostbindings", name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			input := filepath.Join(dir, fixture+".prosa")
			output := filepath.Join(dir, "parser.go")
			args := []string{"generate-go", "-in", input, "-out", output, "-package", "fixture", "-bindings", filepath.Join(dir, fixture+".bindings.json")}
			if err := run(args); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			source, err := os.ReadFile(input)
			if err != nil {
				t.Fatal(err)
			}
			mutated := strings.Replace(string(source), "shared.Count->count", "shared.Count->count shared.Count", 1)
			if err := os.WriteFile(input, []byte(mutated), 0644); err != nil {
				t.Fatal(err)
			}
			at := strings.Index(mutated, "shared.Count->count shared.Count") + len("shared.Count->count ")
			err = run(args)
			var diagnostic *fragments.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Span.Start != at || diagnostic.Line != 4 || !strings.Contains(diagnostic.Message, "must be directly captured") {
				t.Fatalf("%#v %v", diagnostic, err)
			}
			after, err := os.ReadFile(output)
			if err != nil || string(before) != string(after) {
				t.Fatal("invalid grammar replaced output", err)
			}
		})
	}
}

func TestGenerateGoRecursivePreservesOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cycle.prosa")
	out := filepath.Join(dir, "rules.go")
	bindings := filepath.Join(dir, "bindings.json")
	good := `node A = "(" A ")" | Scalar` + "\n"
	binding := `{"operands":{"Scalar":{"kind":"node","rule":"p.Make(\"scalar\",\"scalar\",p.Tok(p.Kind(\"name\")))"}},"rules":{"A":{},"B":{}}}`
	// Each mutation retains a previously generated, usable file.
	for _, tc := range []struct{ source, overrides, want string }{
		{"node A = A | Scalar\n", "", "zero-progress"},
		{"node A = B\nnode B = A | Scalar\n", "", "zero-progress"},
		{"node A = \"(\"? A | Scalar\n", "", "zero-progress"},
		{good, `,"literals":{"(":"p.Opt(p.Tok(p.Word(\"(\")))"}`, "zero-progress"},
		{good, `,"parameters":[{"name":"inherited","type":"p.Rule"}],"arguments":["p.Opt(inherited)"]`, "recursive parameters"},
	} {
		base := strings.Replace(binding, `,"B":{}`, "", 1)
		if strings.Contains(tc.source, "node B") {
			base = binding
		}
		if err := os.WriteFile(path, []byte(good), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bindings, []byte(base), 0600); err != nil {
			t.Fatal(err)
		}
		// Supply B for the validation closure only when the mutation introduces it.
		if strings.Contains(tc.source, "node B") {
			if err := os.WriteFile(path, []byte("node A = \"(\" B | Scalar\nnode B = A \")\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		args := []string{"generate-go", "-in", path, "-select", "A", "-out", out, "-package", "generated", "-bindings", bindings}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		previous, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
			t.Fatal(err)
		}
		if tc.overrides != "" {
			mutated := strings.TrimSuffix(base, "}") + tc.overrides + "}"
			if tc.want == "recursive parameters" {
				mutated = strings.Replace(base, `"A":{}`, `"A":{`+strings.TrimPrefix(tc.overrides, ",")+`}`, 1)
			}
			if err := os.WriteFile(bindings, []byte(mutated), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err = run(args)
		var diagnostic *fragments.Diagnostic
		if !errors.As(err, &diagnostic) || !strings.Contains(err.Error(), tc.want) || diagnostic.Line != 1 || string(diagnostic.Span.Source) != path {
			t.Fatalf("diagnostic %#v: %v", diagnostic, err)
		}
		current, err := os.ReadFile(out)
		if err != nil || string(current) != string(previous) {
			t.Fatal("last good output replaced", err)
		}
	}
}

func TestRecursiveRegistrationReservedNamePreservesOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.prosa")
	out := filepath.Join(dir, "rules.go")
	bindings := filepath.Join(dir, "bindings.json")
	if err := os.WriteFile(path, []byte("node ules = \"x\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bindings, []byte(`{"prefix":"r","rules":{"ules":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"generate-go", "-in", path, "-select", "ules", "-bindings", bindings, "-out", out, "-package", "generated"}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("node ules = \"(\" ules \")\" | \"x\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err = run(args)
	var diagnostic *fragments.Diagnostic
	if !errors.As(err, &diagnostic) || diagnostic.Line != 1 || string(diagnostic.Span.Source) != path || !strings.Contains(diagnostic.Message, "rules is reserved by recursive registration") {
		t.Fatalf("%#v %v", diagnostic, err)
	}
	current, err := os.ReadFile(out)
	if err != nil || string(previous) != string(current) {
		t.Fatal("reserved name replaced output", err)
	}
}

func TestRecursiveBoundsTraversalIndependent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bounds.prosa")
	out := filepath.Join(dir, "rules.go")
	bindings := filepath.Join(dir, "bindings.json")
	if err := os.WriteFile(bindings, []byte(`{"rules":{"Entry":{},"A":{},"B":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{`A+ ";" B+`, `B+ ";" A+`} {
		source := "node Entry = " + entry + "\nnode A = \"(\" B \")\" | \"x\"\nnode B = A\n"
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"generate-go", "-in", path, "-select", "Entry", "-bindings", bindings, "-out", out, "-package", "generated"}); err != nil {
			t.Fatal(entry, err)
		}
	}
}

func TestRecursiveRegistrationImportAliasPreservesOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "entry.prosa")
	out := filepath.Join(dir, "rules.go")
	bindings := filepath.Join(dir, "bindings.json")
	if err := os.WriteFile(bindings, []byte(`{"imports":{"string":"strings"},"rules":{"Entry":{"guard":"func(p.View) bool { return string.HasPrefix(\"x\", \"x\") }"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"generate-go", "-in", path, "-select", "Entry", "-bindings", bindings, "-out", out, "-package", "generated"}
	if err := os.WriteFile(path, []byte("node Entry = \"x\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err != nil {
		t.Fatal("acyclic control", err)
	}
	previous, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("node Entry = \"(\" Entry \")\" | \"x\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err = run(args)
	var diagnostic *fragments.Diagnostic
	if !errors.As(err, &diagnostic) || diagnostic.Line != 1 || string(diagnostic.Span.Source) != path || !strings.Contains(diagnostic.Message, "import alias string is reserved") {
		t.Fatalf("%#v %v", diagnostic, err)
	}
	current, err := os.ReadFile(out)
	if err != nil || string(previous) != string(current) {
		t.Fatal("reserved alias replaced output", err)
	}
}

func TestRecursiveRegistrationEntryAliasPreservesOutput(t *testing.T) {
	for _, prefix := range []string{"Prosa", "Custom"} {
		t.Run(prefix, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "entry.prosa")
			out := filepath.Join(dir, "rules.go")
			bindings := filepath.Join(dir, "bindings.json")
			alias := prefix + "RegisterRules"
			binding := `{"prefix":"` + prefix + `","imports":{"` + alias + `":"strings"},"rules":{"Entry":{"guard":"func(p.View) bool { return ` + alias + `.HasPrefix(\"x\", \"x\") }"}}}`
			if err := os.WriteFile(bindings, []byte(binding), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"generate-go", "-in", path, "-select", "Entry", "-bindings", bindings, "-out", out, "-package", "generated"}
			if err := os.WriteFile(path, []byte("node Entry = \"x\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := run(args); err != nil {
				t.Fatal("acyclic control", err)
			}
			previous, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("node Entry = \"(\" Entry \")\" | \"x\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			err = run(args)
			var diagnostic *fragments.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Line != 1 || string(diagnostic.Span.Source) != path || !strings.Contains(diagnostic.Message, "import alias "+alias+" collides") {
				t.Fatalf("%#v %v", diagnostic, err)
			}
			current, err := os.ReadFile(out)
			if err != nil || string(previous) != string(current) {
				t.Fatal("reserved entry alias replaced output", err)
			}
		})
	}
}

func TestCheckCommand(t *testing.T) {
	// Capture stdout to verify check succeeds silently.
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old; r.Close(); w.Close() })

	validCases := []struct {
		name string
		args []string
	}{
		{
			name: "standalone",
			args: []string{"check", "-in", "../../examples/assignments/assignments.prosa"},
		},
		{
			name: "rootless-host",
			args: []string{"check", "-in", "../../examples/calls/call.prosa", "-select", "FunctionCall", "-bindings", "../../examples/calls/call.bindings.json"},
		},
		{
			name: "rooted-host-entry-rule",
			args: []string{"check", "-in", "../../gogen/testdata/hostbindings/top.prosa", "-entry-rule", "Top", "-bindings", "../../gogen/testdata/hostbindings/top.bindings.json"},
		},
	}
	for _, tc := range validCases {
		if err := run(tc.args); err != nil {
			w.Close()
			os.Stdout = old
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	w.Close()
	os.Stdout = old
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("expected silent stdout from check, got %q", string(out))
	}

	// Imported grammar diagnostic retains defining file and writes no output files.
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "shared"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top.prosa", "top.bindings.json", "shared/count.prosa"} {
		data, err := os.ReadFile(filepath.Join("../../gogen/testdata/hostbindings", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	topPath := filepath.Join(dir, "top.prosa")
	bindingsPath := filepath.Join(dir, "top.bindings.json")
	countPath := filepath.Join(dir, "shared/count.prosa")

	// Unknown entry rules identify the entry grammar file regardless of rule name.
	for _, missing := range []string{"Missing", "binding"} {
		err = run([]string{"check", "-in", topPath, "-entry-rule", missing, "-bindings", bindingsPath})
		if err == nil || !strings.HasPrefix(err.Error(), topPath+": ") || strings.Contains(err.Error(), bindingsPath) || !strings.Contains(err.Error(), `unknown entry rule "`+missing+`"`) {
			t.Fatalf("expected entry-file path on unknown entry rule %q, got %v", missing, err)
		}
	}

	// Malformed bindings JSON identifies the bindings file.
	badJSON := filepath.Join(dir, "bad.bindings.json")
	if err := os.WriteFile(badJSON, []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", badJSON})
	if err == nil || !strings.Contains(err.Error(), badJSON) {
		t.Fatalf("expected bindings path on malformed JSON, got %v", err)
	}

	// Invalid binding declaration selector identifies the bindings file.
	badRule := filepath.Join(dir, "badrule.bindings.json")
	topBindings, err := os.ReadFile(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	badRuleJSON := strings.Replace(string(topBindings), `"rules": {`, `"rules": {"NoSuchRule": {}, `, 1)
	if err := os.WriteFile(badRule, []byte(badRuleJSON), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", badRule})
	if err == nil || !strings.HasPrefix(err.Error(), badRule+": ") || !strings.Contains(err.Error(), "NoSuchRule") {
		t.Fatalf("expected bindings path on invalid binding declaration, got %v", err)
	}

	// Pure rule-option, prefix, and capture-shape failures identify the bindings file in check
	// while preserving the existing generate-go diagnostic format.
	for _, tc := range []struct {
		file, oldText, newText, want string
	}{
		{"lookahead.bindings.json", `"Top": {`, `"Top": {"lookahead": -1, `, "lookahead must be nonnegative"},
		{"prefix.bindings.json", `"prefix": "Prosa"`, `"prefix": "1Invalid"`, `invalid generated name "1Invalid`},
		{"shape.bindings.json", `"shape": "required"`, `"shape": "bogus"`, `invalid capture shape "bogus"`},
	} {
		path := filepath.Join(dir, tc.file)
		mutated := strings.Replace(string(topBindings), tc.oldText, tc.newText, 1)
		if err := os.WriteFile(path, []byte(mutated), 0644); err != nil {
			t.Fatal(err)
		}
		err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", path})
		if err == nil || !strings.HasPrefix(err.Error(), path+": ") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected bindings path in check, got %v", tc.file, err)
		}
		genErr := run([]string{"generate-go", "-in", topPath, "-out", filepath.Join(dir, "never.go"), "-package", "sql", "-entry-rule", "Top", "-bindings", path})
		var genDiag *fragments.Diagnostic
		if !errors.As(genErr, &genDiag) || strings.HasPrefix(genErr.Error(), path+": ") || !strings.Contains(genErr.Error(), tc.want) {
			t.Fatalf("%s: expected unchanged generate-go diagnostic, got %v", tc.file, genErr)
		}
	}

	// Binding operand-kind and synthesized Go parameter-type failures also identify
	// the bindings file in check while preserving generate-go stderr.
	badKind := filepath.Join(dir, "operand_kind.bindings.json")
	badKindJSON := strings.Replace(string(topBindings), `"Number": {"kind": "token"`, `"Number": {"kind": "bogus"`, 1)
	if err := os.WriteFile(badKind, []byte(badKindJSON), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", badKind})
	if err == nil || !strings.HasPrefix(err.Error(), badKind+": ") || !strings.Contains(err.Error(), `invalid host operand "Number"`) {
		t.Fatalf("operand_kind: expected bindings path in check, got %v", err)
	}
	genErr := run([]string{"generate-go", "-in", topPath, "-out", filepath.Join(dir, "never.go"), "-package", "sql", "-entry-rule", "Top", "-bindings", badKind})
	var genDiag *fragments.Diagnostic
	if !errors.As(genErr, &genDiag) || string(genDiag.Span.Source) != countPath || !strings.Contains(genErr.Error(), "got Number (bogus)") {
		t.Fatalf("operand_kind: expected unchanged generate-go diagnostic, got %v", genErr)
	}

	badParamType := filepath.Join(dir, "param_type.bindings.json")
	badParamTypeJSON := strings.Replace(string(topBindings), `"Top": {`, `"Top": {"parameters": [{"name":"param","type":"1"}], "arguments": ["1"], `, 1)
	if err := os.WriteFile(badParamType, []byte(badParamTypeJSON), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", badParamType})
	if err == nil || !strings.HasPrefix(err.Error(), badParamType+": ") || !strings.Contains(err.Error(), "missing ',' in parameter list") {
		t.Fatalf("param_type: expected bindings path in check, got %v", err)
	}
	genErr = run([]string{"generate-go", "-in", topPath, "-out", filepath.Join(dir, "never.go"), "-package", "sql", "-entry-rule", "Top", "-bindings", badParamType})
	if genErr == nil || strings.HasPrefix(genErr.Error(), badParamType+": ") || !strings.Contains(genErr.Error(), "missing ',' in parameter list") {
		t.Fatalf("param_type: expected unchanged generate-go error, got %v", genErr)
	}

	// Conflicting fields.<n>.operand and fieldOperands.<n> identifies both keys and the bindings file
	// in check while preserving generate-go stderr.
	conflictPath := filepath.Join(dir, "field_operands_conflict.bindings.json")
	conflictJSON := strings.Replace(string(topBindings), `"fields": {`, `"fieldOperands": {"count": ["Count"]}, "fields": {`, 1)
	if err := os.WriteFile(conflictPath, []byte(conflictJSON), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", conflictPath})
	if err == nil || !strings.HasPrefix(err.Error(), conflictPath+": ") || !strings.Contains(err.Error(), "fields.count.operand") || !strings.Contains(err.Error(), "fieldOperands.count") {
		t.Fatalf("field_operands_conflict: expected bindings path and conflicting keys in check, got %v", err)
	}
	genErr = run([]string{"generate-go", "-in", topPath, "-out", filepath.Join(dir, "never.go"), "-package", "sql", "-entry-rule", "Top", "-bindings", conflictPath})
	if !errors.As(genErr, &genDiag) || strings.HasPrefix(genErr.Error(), conflictPath+": ") || !strings.Contains(genErr.Error(), "incompatible capture count: expected operand Count (allowed set [Count])") {
		t.Fatalf("field_operands_conflict: expected unchanged generate-go diagnostic, got %v", genErr)
	}

	// Conflicting fields.<n>.operand and fieldOperands.<n> also identifies the bindings file
	// in check when live and legacy dead cardinality differ, preserving legacy control and generate-go stderr.
	mixedPath := filepath.Join(dir, "mixed.prosa")
	if err := os.WriteFile(mixedPath, []byte(`node Entry = Scalar->value ((Scalar->value){0} "x")*`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mixedLegacy := filepath.Join(dir, "mixed_legacy.bindings.json")
	mixedLegacyJSON := `{"operands":{"Scalar":{"kind":"node","rule":"p.Make(\"scalar\",\"scalar\",p.Tok(p.Kind(\"name\")))"}},"rules":{"Entry":{"slot":"\"entry\"","kind":"\"entry\"","fields":{"value":{"operand":"Scalar","shape":"list"}}}}}`
	if err := os.WriteFile(mixedLegacy, []byte(mixedLegacyJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", mixedPath, "-select", "Entry", "-bindings", mixedLegacy}); err != nil {
		t.Fatalf("mixed legacy control failed: %v", err)
	}
	mixedConflict := filepath.Join(dir, "mixed_conflict.bindings.json")
	mixedConflictJSON := strings.Replace(mixedLegacyJSON, `"fields":`, `"fieldOperands":{"value":["Scalar"]},"fields":`, 1)
	if err := os.WriteFile(mixedConflict, []byte(mixedConflictJSON), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", mixedPath, "-select", "Entry", "-bindings", mixedConflict})
	if err == nil || !strings.HasPrefix(err.Error(), mixedConflict+": ") || !strings.Contains(err.Error(), "fields.value.operand") || !strings.Contains(err.Error(), "fieldOperands.value") {
		t.Fatalf("mixed_conflict: expected bindings path and conflicting keys in check, got %v", err)
	}
	genErr = run([]string{"generate-go", "-in", mixedPath, "-select", "Entry", "-out", filepath.Join(dir, "never.go"), "-package", "mixed", "-bindings", mixedConflict})
	if !errors.As(genErr, &genDiag) || strings.HasPrefix(genErr.Error(), mixedConflict+": ") || !strings.Contains(genErr.Error(), "incompatible capture value: expected list, got required") {
		t.Fatalf("mixed_conflict: expected unchanged generate-go diagnostic, got %v", genErr)
	}

	// Trailing JSON in a relative file named "binding" still prefixes that filename in check.
	trailingPath := filepath.Join(dir, "binding")
	if err := os.WriteFile(trailingPath, []byte("{} {}"), 0644); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", "binding"})
	if chErr := os.Chdir(wd); chErr != nil {
		t.Fatal(chErr)
	}
	if err == nil || err.Error() != "binding: trailing binding value" {
		t.Fatalf("expected bindings filename on trailing JSON, got %v", err)
	}

	// Imported grammar failure retains the defining file's *fragments.Diagnostic.
	if err := os.WriteFile(countPath, []byte("node Count = Number?\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"check", "-in", topPath, "-entry-rule", "Top", "-bindings", bindingsPath})
	var diag *fragments.Diagnostic
	if !errors.As(err, &diag) || string(diag.Span.Source) != countPath || diag.Line != 1 || !strings.Contains(diag.Message, "exactly one Number") {
		t.Fatalf("expected imported defining-file diagnostic, got %#v (%v)", diag, err)
	}

	// Verify check did not create any stray files in dir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	expectedEntries := map[string]bool{
		"bad.bindings.json":                     true,
		"badrule.bindings.json":                 true,
		"binding":                               true,
		"field_operands_conflict.bindings.json": true,
		"lookahead.bindings.json":               true,
		"mixed.prosa":                           true,
		"mixed_conflict.bindings.json":          true,
		"mixed_legacy.bindings.json":            true,
		"operand_kind.bindings.json":            true,
		"param_type.bindings.json":              true,
		"prefix.bindings.json":                  true,
		"shape.bindings.json":                   true,
		"shared":                                true,
		"top.bindings.json":                     true,
		"top.prosa":                             true,
	}
	if len(entries) != len(expectedEntries) {
		t.Fatalf("unexpected files after check: %v", entries)
	}
	for _, entry := range entries {
		if !expectedEntries[entry.Name()] {
			t.Fatalf("unexpected file created by check: %s", entry.Name())
		}
	}

	// CLI flag validation errors.
	for _, args := range [][]string{
		{"check"},
		{"check", "../../examples/assignments/assignments.prosa"},
		{"check", "-in", topPath, "-select", "Top", "-entry-rule", "Top"},
		{"check", "-in", filepath.Join(dir, "missing.prosa")},
	} {
		if err := run(args); err == nil {
			t.Fatalf("accepted invalid check invocation %v", args)
		}
	}
}

func TestUnknownAndRemovedCommands(t *testing.T) {
	if err := run(nil); err == nil || !strings.Contains(err.Error(), "usage: prosa check") {
		t.Fatalf("expected usage error for empty args, got %v", err)
	}
	for _, args := range [][]string{
		{"parse", "../../examples/assignments/assignments.prosa"},
		{"generate", "../../examples/assignments/assignments.prosa", t.TempDir()},
		{"unknown"},
	} {
		err := run(args)
		if err == nil || !strings.Contains(err.Error(), "unknown command") || !strings.Contains(err.Error(), "usage: prosa check") {
			t.Fatalf("expected unknown command error for %v, got %v", args, err)
		}
	}
}

func TestCheckAndGenerateChoicePolicySkipAndStandaloneRecursion(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "expr.prosa")
	out := filepath.Join(dir, "parser.go")
	good := `language Expr
skip WS = [" " | "\t" | "\n"]+
token Ident = [a-z]+
root Stmt = "a" "b" | "a" "b" "c" | "(" Stmt ")" | Ident
`
	if err := os.WriteFile(in, []byte(good), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", in, "-choice-policy", "longest"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"generate-go", "-in", in, "-out", out, "-package", "expr", "-choice-policy", "longest"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), "Policy: p.Longest") || !strings.Contains(string(before), "prosaSkipTokens") {
		t.Fatalf("missing longest policy or skip runtime:\n%s", before)
	}
	// Invalid choice policy fails check and preserves existing generate-go output.
	if err := run([]string{"check", "-in", in, "-choice-policy", "all"}); err == nil || !strings.Contains(err.Error(), "invalid choice policy") {
		t.Fatalf("expected invalid choice policy on check, got %v", err)
	}
	if err := run([]string{"generate-go", "-in", in, "-out", out, "-package", "expr", "-choice-policy", "all"}); err == nil || !strings.Contains(err.Error(), "invalid choice policy") {
		t.Fatalf("expected invalid choice policy on generate-go, got %v", err)
	}
	// Zero-progress standalone recursion fails cleanly without overwriting existing output.
	bad := "language Expr\ntoken Ident = [a-z]+\nroot Stmt = Stmt | Ident\n"
	if err := os.WriteFile(in, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"generate-go", "-in", in, "-out", out, "-package", "expr"})
	var diag *fragments.Diagnostic
	if !errors.As(err, &diag) || !strings.Contains(diag.Message, "zero-progress") || diag.Line != 3 {
		t.Fatalf("expected zero-progress diagnostic at line 3, got %v", err)
	}
	after, err := os.ReadFile(out)
	if err != nil || string(before) != string(after) {
		t.Fatalf("failed generation overwrote output: %v", err)
	}
	// Invalid rule choicePolicy in bindings is attributed to bindings file by check.
	frag := filepath.Join(dir, "frag.prosa")
	if err := os.WriteFile(frag, []byte("node A = \"a\" | \"b\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	badBindings := filepath.Join(dir, "bad_policy.json")
	if err := os.WriteFile(badBindings, []byte(`{"rules":{"A":{"choicePolicy":"bogus"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", frag, "-select", "A", "-bindings", badBindings}); err == nil || !strings.Contains(err.Error(), badBindings+":") || !strings.Contains(err.Error(), "invalid choice policy") {
		t.Fatalf("expected bindings-attributed choicePolicy error, got %v", err)
	}
}

func TestCheckAndGenerateExprAndDefaultRules(t *testing.T) {
	dir := t.TempDir()
	frag := filepath.Join(dir, "expr.prosa")
	src := `node Atom = Num | "(" Expr ")"
expr Expr = {
    atom Atom;
    infix left 10 PlusOp as Add;
    infix left 20 "*" as Mul;
}
`
	if err := os.WriteFile(frag, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	goodBindings := filepath.Join(dir, "good.json")
	goodJSON := `{
  "operands": {
    "Num": {"kind": "token", "rule": "p.Tok(p.Kind(\"NUM\"))"},
    "PlusOp": {"kind": "token", "rule": "p.Tok(p.Kind(\"ADD\"))", "pattern": "p.Kind(\"ADD\")"}
  },
  "literalPatterns": {"*": "p.Kind(\"STAR\")"},
  "defaultRules": {"slotPrefix": "calc.", "kindPrefix": "calc:"}
}`
	if err := os.WriteFile(goodBindings, []byte(goodJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", frag, "-select", "Expr", "-bindings", goodBindings}); err != nil {
		t.Fatalf("check with expr + defaultRules failed: %v", err)
	}
	out := filepath.Join(dir, "expr_gen.go")
	if err := run([]string{"generate-go", "-in", frag, "-select", "Expr", "-bindings", goodBindings, "-out", out, "-package", "calc"}); err != nil {
		t.Fatalf("generate-go with expr + defaultRules failed: %v", err)
	}
	code, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(code), "p.Expr(") || !strings.Contains(string(code), `Kind: "calc:Add"`) {
		t.Fatalf("unexpected generated expr code: %v\n%s", err, code)
	}

	// Missing Operand.Pattern is attributed to the bindings file by check.
	badBindings := filepath.Join(dir, "missing_pattern.json")
	badJSON := `{
  "operands": {
    "Num": {"kind": "token", "rule": "p.Tok(p.Kind(\"NUM\"))"},
    "PlusOp": {"kind": "token", "rule": "p.Tok(p.Kind(\"ADD\"))"}
  },
  "defaultRules": {"kindPrefix": "calc:"}
}`
	if err := os.WriteFile(badBindings, []byte(badJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", frag, "-select", "Expr", "-bindings", badBindings}); err == nil || !strings.Contains(err.Error(), badBindings+":") || !strings.Contains(err.Error(), "missing host pattern binding") {
		t.Fatalf("expected bindings-attributed missing pattern error, got %v", err)
	}
}
