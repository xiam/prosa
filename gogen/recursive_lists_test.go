package gogen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

const recursiveListGrammar = `token Name = "a" | "b" | "é"
node List = List "," Name->items | Name->items
`

func TestRecursiveListBoundaries(t *testing.T) {
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct {
			name, declarations, use string
		}{
			{"direct", `node Entry = List "," Name`, "Entry"},
			{"nested", "node Inner = List\nnode Entry = Inner \",\" Name", "Inner"},
			{"nullable-suffix", "node Inner = List \"!\"?\nnode Entry = Inner \",\" Name", "Inner"},
			{"nullable-reference", "node Empty = \"!\"?\nnode Entry = List Empty \",\" Name", "Entry"},
			{"zero-count-suffix", `node Entry = List ")"{0} "," Name`, "Entry"},
			{"named-token", "token Delimiter = \",\"\nnode Entry = List Delimiter Name", "Entry"},
			{"repeated-use", `node Entry = ("," List)+`, "Entry"},
			{"exact-use", `node Entry = ("," List){2}`, "Entry"},
			{"expression-atom", "expr Expression = atom List\nnode Entry = Expression", "Expression"},
			{"entry-override", "node Inner = List\nnode Entry = Inner \",\" Name", "Inner"},
		} {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				body := recursiveListGrammar + tc.declarations + "\n"
				path := put(t, t.TempDir(), "list.prosa", body)
				selection := "Entry"
				options := Options{Package: "generated", ChoicePolicy: policy}
				if tc.name == "entry-override" {
					selection = "List"
					options.EntryRule = "Entry"
				}
				program := compile(t, path, selection, nil)
				_, err := Generate(program, options)
				var diagnostic *f.Diagnostic
				if !errors.As(err, &diagnostic) {
					t.Fatalf("expected use-site diagnostic, got %v", err)
				}
				ruleStart := strings.Index(body, tc.use+" =")
				offset := ruleStart + strings.Index(body[ruleStart:], "List")
				if diagnostic.Span.Start != offset || diagnostic.Span.End != offset+len("List") ||
					string(diagnostic.Span.Source) != path || diagnostic.Line != strings.Count(body[:offset], "\n")+1 ||
					!strings.Contains(diagnostic.Message, "list List in "+tc.use) ||
					!strings.Contains(diagnostic.Message, `caller continuation may match separator ","`) {
					t.Fatalf("unexpected diagnostic %#v", diagnostic)
				}
			})
		}
	}
}

func TestRecursiveListReachableRules(t *testing.T) {
	path := put(t, t.TempDir(), "list.prosa", recursiveListGrammar+`node Dead = List "," Name
node Live = List
node Entry = Live (Dead ","){0} ";"
`)
	program := compile(t, path, "Entry", nil)
	g := &generator{p: program}
	lists, err := g.lowerRecursiveLists()
	if err != nil || len(lists) != 1 {
		t.Fatalf("expected one lowered list: %v", err)
	}
	entry, _ := g.lookup(program.Selected.ID)
	rules := g.listReachableRules(entry)
	var names []string
	for _, rule := range rules {
		names = append(names, rule.Name)
	}
	if got := strings.Join(names, " "); got != "Entry Live List" {
		t.Fatalf("reachable rules %s", got)
	}
}

func TestRecursiveListBoundaryForwardNullableAliases(t *testing.T) {
	var body strings.Builder
	body.WriteString(recursiveListGrammar)
	body.WriteString("node Entry = List Alias0 \",\" Name\n")
	for i := range 80 {
		fmt.Fprintf(&body, "node Alias%d = Alias%d\n", i, i+1)
	}
	body.WriteString("node Alias80 = \"!\"?\n")
	path := put(t, t.TempDir(), "list.prosa", body.String())
	_, err := Generate(compile(t, path, "Entry", nil), Options{Package: "generated"})
	var diagnostic *f.Diagnostic
	if !errors.As(err, &diagnostic) || diagnostic.Line != 3 ||
		!strings.Contains(diagnostic.Message, "caller continuation may match separator") {
		t.Fatalf("expected the nullable aliases to expose the shared separator, got %v", err)
	}
}

func TestRecursiveListBoundaryWideCaller(t *testing.T) {
	var body strings.Builder
	body.WriteString("language Wide\ntoken Item = \"a\"\n")
	alternatives := make([]string, 256)
	for i := range alternatives {
		alternatives[i] = fmt.Sprintf("Alt%d", i)
		fmt.Fprintf(&body, "node %s = \"!\"?\n", alternatives[i])
	}
	lists := make([]string, 16)
	for i := range lists {
		lists[i] = fmt.Sprintf("List%d", i)
		fmt.Fprintf(&body, "node %s = %s %q Item | Item\n", lists[i], lists[i], fmt.Sprintf("%d:", i))
	}
	choice := "(" + strings.Join(alternatives, " | ") + ")"
	fmt.Fprintf(&body, "root Entry = %s \";\" | (%s) Follow\n", choice, strings.Join(lists, " | "))
	for _, policy := range []string{"first", "longest"} {
		for _, suffix := range []string{"z", "0:"} {
			path := put(t, t.TempDir(), "wide.prosa", body.String()+fmt.Sprintf("node Follow = %s %q\n", choice, suffix))
			_, err := Generate(compile(t, path, "", nil), Options{Package: "generated", ChoicePolicy: policy})
			if suffix == "z" {
				if err != nil {
					t.Fatalf("%s: disjoint caller: %v", policy, err)
				}
			} else {
				var diagnostic *f.Diagnostic
				if !errors.As(err, &diagnostic) || !strings.Contains(diagnostic.Message, `list List0 in Entry: caller continuation may match separator "0:"`) {
					t.Fatalf("%s: expected overlap through the wide nullable choice, got %v", policy, err)
				}
			}
		}
	}
}

func TestRecursiveListUnsupportedShapes(t *testing.T) {
	for _, tc := range []struct {
		name, body, extra, want string
		host                    bool
	}{
		{name: "alternative", body: `List "," Name | Name | "b"`, want: "one base arm"},
		{name: "recursive-capture", body: `List->prior "," Name | Name`, want: "list reference must be uncaptured"},
		{name: "captured-separator", body: `List ","->punctuation Name | Name`, want: "uncaptured nonempty literal"},
		{name: "nullable-separator", body: `List ","? Name | Name`, want: "uncaptured nonempty literal"},
		{name: "different-item", body: `List "," "a" | "b"`, want: "same item"},
		{name: "different-field", body: `List "," Name->later | Name->first`, want: "same capture field"},
		{name: "compound-capture", body: `List "," (Name Name)->items | (Name Name)->items`, want: "one literal, token, or node item"},
		{name: "nullable-base", body: `List "," Maybe | Maybe`, extra: "node Maybe = Name?\n", want: "base item must consume"},
		{name: "zero-yield-cycle", body: `List "," Loop | Loop`, extra: "node Loop = List\n", want: "unsafe zero-progress recursive declaration"},
		{name: "host", body: `List "," Name | Name`, want: "require standalone Go generation", host: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "token Name = \"a\"\nnode List = " + tc.body + "\n" + tc.extra
			path := put(t, t.TempDir(), "list.prosa", body)
			options := Options{Package: "generated"}
			if tc.host {
				options.Bindings = &Bindings{}
			}
			_, err := Generate(compile(t, path, "List", nil), options)
			var diagnostic *f.Diagnostic
			if !errors.As(err, &diagnostic) || string(diagnostic.Span.Source) != path ||
				!strings.Contains(diagnostic.Message, tc.want) {
				t.Fatalf("expected %q at its defining file, got %v", tc.want, err)
			}
		})
	}
}

func TestGeneratedRecursiveLists(t *testing.T) {
	// Every generated package uses the same independent expected fields and
	// spans. The explicit repetition and fixed split are separate grammars.
	fixture, err := os.ReadFile("testdata/recursion/list_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	repeated := strings.Replace(recursiveListGrammar, `List "," Name->items | Name->items`, `Name->items ("," Name->items)*`, 1)
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct{ name, grammar, selected, cases string }{
			{"list", recursiveListGrammar, "List", "standalone"},
			{"manual", repeated, "List", "standalone"},
			{"terminated", recursiveListGrammar + "node Inner = List->list \"!\"?\nnode Entry = Inner->inner \";\"\n", "Entry", "terminated"},
			{"manual_terminated", repeated + "node Inner = List->list \"!\"?\nnode Entry = Inner->inner \";\"\n", "Entry", "terminated"},
			{"named_terminator", recursiveListGrammar + "token Stop = \";\" | \",x\"\nnode Inner = List->list \"!\"?\nnode Entry = Inner->inner Stop\n", "Entry", "terminated"},
			{"naive", repeated + "node Entry = List->list \",\" Name->final\n", "Entry", "naive"},
			{"fixed", "token Name = \"a\" | \"b\"\nnode List = Name->items\nnode Entry = List->list \",\" Name->final\n", "Entry", "fixed"},
			{"node_items", "token Name = \"a\" | \"b\"\nnode Item = Name->name\nnode List = List \",\" Item->items | Item->items\n", "List", "node_items"},
			{"item_owns_comma", "token Name = \"a\" | \"b\"\nnode Item = Name->name \",\"?\nnode List = List \",\" Item->items | Item->items\n", "List", "item_owns_comma"},
			{"uncaptured", strings.ReplaceAll(recursiveListGrammar, "->items", ""), "List", "uncaptured"},
			{"dead_use", recursiveListGrammar + "node Entry = (List \",\" Name){0} \";\"\n", "Entry", "dead_use"},
		} {
			dir := filepath.Join(policy, tc.name)
			path := put(t, t.TempDir(), "list.prosa", tc.grammar)
			program := compile(t, path, tc.selected, nil)
			original := program.Selected.Expression
			files[filepath.Join(dir, "parser.go")] = string(emit(t, program, Options{Package: "generated", ChoicePolicy: policy}))
			files[filepath.Join(dir, "parser_test.go")] = strings.ReplaceAll(string(fixture), "CASE_NAME", tc.cases)
			if program.Selected.Expression != original {
				t.Fatal("generator modified the resolved grammar")
			}
		}
	}
	runGenerated(t, files)
}

func TestRecursiveListImportedCallerDiagnostic(t *testing.T) {
	dir := t.TempDir()
	inner := put(t, dir, "list.prosa", recursiveListGrammar+"node Inner = List\n")
	entry := put(t, dir, "entry.prosa", `import "list.prosa" as shared
node Entry = shared.Inner "," shared.Name
`)
	_, err := Generate(compile(t, entry, "Entry", nil), Options{Package: "generated"})
	var diagnostic *f.Diagnostic
	if !errors.As(err, &diagnostic) || string(diagnostic.Span.Source) != inner || diagnostic.Line != 3 ||
		!strings.Contains(diagnostic.Message, "caller continuation may match separator") {
		t.Fatalf("expected imported list use-site diagnostic, got %v", err)
	}
}

func TestGeneratedRecursiveRootListLiteralKinds(t *testing.T) {
	src := "language Demo\nroot Items = Items \",\" \"x\" | \"x\"\n"
	path := put(t, t.TempDir(), "items.prosa", src)
	program := compile(t, path, "", nil)
	files := map[string]string{
		"parser.go": string(emit(t, program, Options{Package: "generated"})),
		"parser_test.go": `package generated

import "testing"

func TestRecursiveRootLiteralKinds(t *testing.T) {
	tokens, err := Tokens("input", "x,x")
	if err != nil {
		t.Fatalf("Tokens: %v", err)
	}
	want := []string{"$literal0", "$literal1", "$literal0"}
	if len(tokens) != len(want) {
		t.Fatalf("len(tokens) = %d, want %d (%+v)", len(tokens), len(want), tokens)
	}
	for i, w := range want {
		if string(tokens[i].Kind) != w {
			t.Fatalf("tokens[%d].Kind = %q, want %q (all: %+v)", i, tokens[i].Kind, w, tokens)
		}
	}
}
`,
	}
	runGenerated(t, files)
}
