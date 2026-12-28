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

const anyofTelescopeGrammar = `language Telescope

class Letter = a-z | A-Z
token Word = Letter+
skip Space = " "+

node Pron = "I"
node Det = "the"
node Noun = "man" | "telescope"
node Verb = "saw"
node Prep = "with"

node PP = Prep->prep NP->np
node NPcore = Det->det Noun->noun | Pron->pron
anyof NP = NPcore->head PP->pp | NPcore->head
anyof VP = Verb->verb NP->obj PP->pp | Verb->verb NP->obj
root S = NP->subj VP->vp "."
`

const anyofStatementsGrammar = `language Statements

class Letter = a-z | A-Z
token Name = Letter+
skip Space = " "+

anyof Statement = Name->type "*" Name->name ";" | Name->left "*" Name->right ";"
root File = Statement->statement
`

const anyofExample4Grammar = `language Telescope

class Letter = a-z | A-Z
token Word = Letter+
skip Space = " "+

node Pron = "I"
node Det = "the"
node Noun = "man" | "telescope"
node Verb = "saw"
node Prep = "with"

node PP = Prep->prep NP->np
node NPcore = Det->det Noun->noun | Pron->pron
anyof NP = NPcore->head PP->pp | NPcore->head
node VP = Verb->verb NP->obj (PP->pp)*
root S = NP->subj VP->vp "."
`

func writeAnyofFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runGeneratedGoTest(t *testing.T, pkg, grammar, policy, testSrc string) {
	t.Helper()
	dir := t.TempDir()
	path := writeAnyofFile(t, dir, "grammar.prosa", grammar)
	prog := compile(t, path, "", nil)
	code := emit(t, prog, Options{Package: pkg, ChoicePolicy: policy})

	pkgDir := filepath.Join(dir, pkg)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAnyofFile(t, pkgDir, "parser.go", string(code))
	writeAnyofFile(t, pkgDir, "parser_test.go", testSrc)

	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	goMod := "module example.com/test\n\ngo 1.23.0\n\nrequire github.com/xiam/prosa v0.0.0\nreplace github.com/xiam/prosa => " + repoRoot + "\n"
	writeAnyofFile(t, dir, "go.mod", goMod)

	cmd := exec.Command("go", "mod", "tidy")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	cmd = exec.Command("go", "test", "-v", "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated test failed (policy=%q): %v\n%s", policy, err, out)
	}
}

func TestAnyofExamples1To4(t *testing.T) {
	for _, policy := range []string{"", "longest"} {
		name := policy
		if name == "" {
			name = "first"
		}
		t.Run("example1_and_2_"+name, func(t *testing.T) {
			testSrc := `package telescope

import (
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestTelescope(t *testing.T) {
	root, err := Parse("ex1.txt", "I saw the man with the telescope.")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := tree.Validate(root); err != nil {
		t.Fatalf("tree.Validate failed: %v", err)
	}
	if root.Info().Kind != "S" {
		t.Fatalf("root kind = %q, want S", root.Info().Kind)
	}
	vpVals := root.Fields["vp"]
	if len(vpVals) != 1 || vpVals[0].Node == nil {
		t.Fatalf("expected 1 vp field value, got %d", len(vpVals))
	}
	vp := vpVals[0].Node
	if vp.Info().Kind != tree.KindAmbiguity {
		t.Fatalf("vp kind = %q, want %q", vp.Info().Kind, tree.KindAmbiguity)
	}
	if len(vp.Fields) != 0 {
		t.Fatalf("expected empty Fields on ambiguity node, got %v", vp.Fields)
	}
	if len(vp.Children) != 2 {
		t.Fatalf("expected 2 VP readings, got %d", len(vp.Children))
	}
	// Reading 1: Verb NP PP
	if vp.Children[0].Info().Kind != "VP" || len(vp.Children[0].Fields["pp"]) != 1 {
		t.Fatalf("reading 1 mismatch: kind=%q pp=%d", vp.Children[0].Info().Kind, len(vp.Children[0].Fields["pp"]))
	}
	// Reading 2: Verb NP (with PP inside NP)
	if vp.Children[1].Info().Kind != "VP" || len(vp.Children[1].Fields["pp"]) != 0 {
		t.Fatalf("reading 2 mismatch: kind=%q pp=%d", vp.Children[1].Info().Kind, len(vp.Children[1].Fields["pp"]))
	}

	// Example 2: single reading -> ordinary VP node, no ambiguity node.
	single, err := Parse("ex2.txt", "I saw the man.")
	if err != nil {
		t.Fatalf("Parse single failed: %v", err)
	}
	if err := tree.Validate(single); err != nil {
		t.Fatalf("tree.Validate single failed: %v", err)
	}
	if single.Fields["vp"][0].Node.Info().Kind != "VP" {
		t.Fatalf("single vp kind = %q, want VP", single.Fields["vp"][0].Node.Info().Kind)
	}
}
`
			runGeneratedGoTest(t, "telescope", anyofTelescopeGrammar, policy, testSrc)
		})

		t.Run("example3_"+name, func(t *testing.T) {
			testSrc := `package statements

import (
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestStatements(t *testing.T) {
	root, err := Parse("ex3.txt", "T * x;")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := tree.Validate(root); err != nil {
		t.Fatalf("tree.Validate failed: %v", err)
	}
	stmt := root.Fields["statement"][0].Node
	if stmt.Info().Kind != tree.KindAmbiguity {
		t.Fatalf("stmt kind = %q, want %q", stmt.Info().Kind, tree.KindAmbiguity)
	}
	if len(stmt.Children) != 2 {
		t.Fatalf("expected 2 Statement readings, got %d", len(stmt.Children))
	}
	r0, r1 := stmt.Children[0], stmt.Children[1]
	if r0.Fields["type"][0].Token.Text != "T" || r0.Fields["name"][0].Token.Text != "x" {
		t.Fatalf("reading 0 fields mismatch: %+v", r0.Fields)
	}
	if r1.Fields["left"][0].Token.Text != "T" || r1.Fields["right"][0].Token.Text != "x" {
		t.Fatalf("reading 1 fields mismatch: %+v", r1.Fields)
	}
}
`
			runGeneratedGoTest(t, "statements", anyofStatementsGrammar, policy, testSrc)
		})

		t.Run("example4_"+name, func(t *testing.T) {
			testSrc := `package telescope4

import (
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestWholeInputAmbiguity(t *testing.T) {
	for _, input := range []string{
		"I saw the man with the telescope.",
		"I saw the man with the telescope. ",
	} {
		wantSpan := tree.Span{Source: "ex4.txt", Start: 0, End: len("I saw the man with the telescope.")}

		root, err := Parse("ex4.txt", input)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", input, err)
		}
		checkRoot(t, "Parse", input, root, wantSpan)

		res, err := ParseWithDiagnostics("ex4.txt", input, ParseOptions{})
		if err != nil {
			t.Fatalf("ParseWithDiagnostics(%q) failed: %v", input, err)
		}
		if len(res.Diagnostics) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", res.Diagnostics)
		}
		checkRoot(t, "ParseWithDiagnostics", input, res.Root, wantSpan)
	}
}

func checkRoot(t *testing.T, fn, input string, root *Node, wantSpan tree.Span) {
	t.Helper()
	if root.Info().Kind != tree.KindAmbiguity {
		t.Fatalf("%s(%q): root kind = %q, want %q", fn, input, root.Info().Kind, tree.KindAmbiguity)
	}
	if root.Info().Span != wantSpan {
		t.Fatalf("%s(%q): root span = %+v, want %+v", fn, input, root.Info().Span, wantSpan)
	}
	if len(root.Children) != 2 {
		t.Fatalf("%s(%q): expected 2 S children, got %d", fn, input, len(root.Children))
	}
	for i, child := range root.Children {
		if child.Info().Kind != "S" {
			t.Fatalf("%s(%q): child[%d] kind = %q, want S", fn, input, i, child.Info().Kind)
		}
		if child.Info().Span != wantSpan {
			t.Fatalf("%s(%q): child[%d] span = %+v, want %+v", fn, input, i, child.Info().Span, wantSpan)
		}
	}
	if err := tree.Validate(root); err != nil {
		t.Fatalf("%s(%q): tree.Validate failed: %v", fn, input, err)
	}
}
`
			runGeneratedGoTest(t, "telescope4", anyofExample4Grammar, policy, testSrc)
		})
	}
}

func TestAnyofRecoveryRefusal(t *testing.T) {
	grammar := `language RecTest

class Letter = a-z | A-Z
token Word = Letter+
token Semi = ";"
skip Space = " "+

node Inner = "x" Word->val Semi
anyof Choice = Inner->in | "y" Word->yval Semi
node Outer = "a" Word->oval Semi
root File = Outer->o Choice->c
`
	testSrc := `package rectest

import (
	"errors"
	"testing"

	p "github.com/xiam/leafkit/parser"
)

func TestRecoveryRefusedForAnyofAndReachable(t *testing.T) {
	// 1. Recovery on an anyof production is refused with ErrGrammar.
	_, err := ParseWithDiagnostics("r.txt", "a foo; y bar;", ParseOptions{
		Recovery: &RecoverySite{Production: "Choice", Field: "yval", SyncToken: "Semi"},
	})
	if !errors.Is(err, p.ErrGrammar) {
		t.Fatalf("expected ErrGrammar for anyof production, got %v", err)
	}

	// 2. Recovery on a production reachable from an anyof rule is refused with ErrGrammar.
	_, err = ParseWithDiagnostics("r.txt", "a foo; x ;", ParseOptions{
		Recovery: &RecoverySite{Production: "Inner", Field: "val", SyncToken: "Semi"},
	})
	if !errors.Is(err, p.ErrGrammar) {
		t.Fatalf("expected ErrGrammar for production reachable from anyof, got %v", err)
	}

	// 3. Recovery on a production outside every anyof rule keeps working.
	res, err := ParseWithDiagnostics("r.txt", "a ; y bar;", ParseOptions{
		Recovery: &RecoverySite{Production: "Outer", Field: "oval", SyncToken: "Semi"},
	})
	if err != nil {
		t.Fatalf("expected recovery outside anyof to succeed, got %v", err)
	}
	if res.Root == nil || len(res.Diagnostics) != 1 || !res.Diagnostics[0].Recovered {
		t.Fatalf("expected 1 recovered diagnostic, got root=%v diags=%+v", res.Root, res.Diagnostics)
	}
}
`
	runGeneratedGoTest(t, "rectest", grammar, "", testSrc)
}

func TestAnyofLeftRecursionAndShadowing(t *testing.T) {
	dir := t.TempDir()

	// Left-recursive anyof stays rejected.
	lrPath := writeAnyofFile(t, dir, "lr.prosa", `language LR
token Word = "a"
node PP = "p"
node NPcore = Word
anyof NP = NP PP | NPcore
root S = NP
`)
	if _, err := Generate(compile(t, lrPath, "", nil), Options{Package: "lr"}); err == nil {
		t.Fatalf("expected left-recursive anyof to be rejected")
	}

	// Top-level alternatives of anyof are never reported as shadowed,
	// while nested choices inside an anyof alternative are still analysed.
	shadowPath := writeAnyofFile(t, dir, "shadow.prosa", `language Sh
token A = "a"
token B = "b"
token C = "c"
anyof Top = A B | A C
anyof Nested = (A B | A C) B | B
root S = Top Nested
`)
	warnings, err := Check(compile(t, shadowPath, "", nil), Options{Package: "sh"})
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	for _, w := range warnings {
		if strings.Contains(w, "of Top") {
			t.Fatalf("top-level alternatives of anyof must not be reported as shadowed: %s", w)
		}
	}
	foundNested := false
	for _, w := range warnings {
		if strings.Contains(w, "of Nested") {
			foundNested = true
		}
	}
	if !foundNested {
		t.Fatalf("expected nested choice inside anyof to be reported as shadowed; warnings=%v", warnings)
	}
}

func TestNoAnyofHasZeroAmbiguityBoilerplate(t *testing.T) {
	dir := t.TempDir()
	path := writeAnyofFile(t, dir, "plain.prosa", `language Plain
token A = "a"
root R = A | "b"
`)
	for _, policy := range []string{"", "longest"} {
		code := string(emit(t, compile(t, path, "", nil), Options{Package: "plain", ChoicePolicy: policy}))
		if strings.Contains(code, "Ambiguity:") || strings.Contains(code, "prosaUnwrapRoot") {
			t.Fatalf("plain grammar (policy=%q) should not emit anyof boilerplate", policy)
		}
	}
}

func TestAnyofGroupedChoiceAndRecursiveListAndZeroCount(t *testing.T) {
	t.Run("grouped_choice_preserves_first_policy", func(t *testing.T) {
		grammar := `language Grouped
anyof Pick = ("a"->left | "a"->right)
root R = Pick->pick
`
		testSrc := `package grouped

import (
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestGrouped(t *testing.T) {
	root, err := Parse("g.txt", "a")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := tree.Validate(root); err != nil {
		t.Fatalf("tree.Validate failed: %v", err)
	}
	pick := root.Fields["pick"][0].Node
	if pick.Info().Kind != "Pick" {
		t.Fatalf("pick kind = %q, want concrete Pick", pick.Info().Kind)
	}
	if len(pick.Fields["left"]) != 1 || len(pick.Fields["right"]) != 0 {
		t.Fatalf("expected left capture only, got %+v", pick.Fields)
	}
}
`
		runGeneratedGoTest(t, "grouped", grammar, "", testSrc)
	})

	t.Run("directly_recursive_list_of_anyof_items", func(t *testing.T) {
		grammar := `language ListAnyof
anyof Item = "a"->left | "a"->right
node Items = Items "," Item->item | Item->item
root R = Items->items
`
		testSrc := `package listanyof

import (
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestRecursiveListAnyof(t *testing.T) {
	root, err := Parse("l.txt", "a,a")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := tree.Validate(root); err != nil {
		t.Fatalf("tree.Validate failed: %v", err)
	}
	items := root.Fields["items"][0].Node.Fields["item"]
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	for i, v := range items {
		if v.Node.Info().Kind != tree.KindAmbiguity || len(v.Node.Children) != 2 {
			t.Fatalf("item[%d]: got kind=%q children=%d, want 2-reading ambiguity", i, v.Node.Info().Kind, len(v.Node.Children))
		}
	}
}
`
		runGeneratedGoTest(t, "listanyof", grammar, "", testSrc)
	})

	t.Run("zero_count_ref_does_not_disable_recovery", func(t *testing.T) {
		grammar := `language ZeroRec
class Letter = a-z | A-Z
token Word = Letter+
token Semi = ";"
skip Space = " "+
node Inner = "x" Word->val Semi
anyof Choice = Inner{0} "y" | "z"
root File = Inner->in Choice->c
`
		testSrc := `package zerorec

import "testing"

func TestZeroCountRecoveryAllowed(t *testing.T) {
	res, err := ParseWithDiagnostics("z.txt", "x ; y", ParseOptions{
		Recovery: &RecoverySite{Production: "Inner", Field: "val", SyncToken: "Semi"},
	})
	if err != nil {
		t.Fatalf("expected recovery on Inner to succeed, got %v", err)
	}
	if res.Root == nil || len(res.Diagnostics) != 1 || !res.Diagnostics[0].Recovered {
		t.Fatalf("expected 1 recovered diagnostic, got root=%v diags=%+v", res.Root, res.Diagnostics)
	}
}
`
		runGeneratedGoTest(t, "zerorec", grammar, "", testSrc)
	})
}

// anyofHostGrammar has the structure of the telescope example with host
// words: single-token classes decided by host guards, two anyof rules, and a
// recursive tail rule.
const anyofHostGrammar = `node Head = Word->w
node Tail = Word->w
node Mark = Word->w
node Link = Word->w
node Lone = Word->w
node Phrase = Link->link Group->group
node Core = Mark->mark Head->head | Lone->lone
anyof Group = Core->core Phrase->phrase | Core->core
anyof Item = Tail->tail Group->group Phrase->phrase | Tail->tail Group->group
node Line = Group->subject Item->item "."
`

// anyofHostBindings binds every word class with a host guard. Group and Item
// come from defaultRules unless group is supplied as an explicit rule.
func anyofHostBindings(prefix, group string) string {
	class := func(name string) string {
		return `"` + name + `": {"slot": "\"` + name + `\"", "kind": "\"` + name + `\"", "guard": "classIs(\"` + name + `\")", "fields": {"w": {"operand": "Word", "shape": "required"}}}`
	}
	rules := []string{class("Head"), class("Tail"), class("Mark"), class("Link"), class("Lone")}
	if group != "" {
		rules = append(rules, `"Group": `+group)
	}
	return `{
  "prefix": "` + prefix + `",
  "operands": {"Word": {"kind": "token", "rule": "p.Tok(p.Kind(\"word\"))", "pattern": "p.Kind(\"word\")"}},
  "defaultRules": {"choicePolicy": "longest"},
  "rules": {` + strings.Join(rules, ",\n") + `}
}`
}

const anyofHostRuntime = `package host

import (
	"fmt"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

// classes is host data: the word classes each word can take.
var classes = map[string][]string{
	"p": {"Lone"}, "t": {"Tail"}, "m": {"Mark"}, "h": {"Head"}, "k": {"Head"},
	"l": {"Link"}, "d": {"Head", "Tail"},
}

// classIs is a guard outside p.Make: it reads the node's tokens with
// Tokens(""), not by capture name.
func classIs(class string) func(p.View) bool {
	return func(v p.View) bool {
		tokens := v.Parts.Tokens("")
		if len(tokens) != 1 {
			return false
		}
		for _, c := range classes[tokens[0].Text] {
			if c == class {
				return true
			}
		}
		return false
	}
}

func maxTokens(n int) func(p.View) bool {
	return func(v p.View) bool { return len(v.Parts.Tokens("")) <= n }
}

type Node struct {
	envelope tree.Envelope
	Fields   map[string][]tree.Node
	Tokens   []p.Token
	Children []tree.Node
}

func (n *Node) Info() tree.Envelope { return n.envelope }
func (n *Node) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.Children) {
		return nil, false
	}
	return n.Children[i], true
}

func builders() p.Builders[tree.Node] {
	return p.Builders[tree.Node]{
		Node: func(b p.Build[tree.Node]) (tree.Node, error) {
			n := &Node{envelope: tree.NewEnvelope(b.Kind, b.Span), Fields: map[string][]tree.Node{}}
			for _, f := range b.Fields {
				n.Fields[f.Name] = append(n.Fields[f.Name], f.Nodes...)
				n.Children = append(n.Children, f.Nodes...)
				for i := 0; i < f.Tokens.Len(); i++ {
					token, _ := f.Tokens.At(i)
					n.Tokens = append(n.Tokens, token)
				}
			}
			return n, nil
		},
		Ambiguity: func(_ string, span tree.Span, alternatives []tree.Node) (tree.Node, error) {
			return &Node{envelope: tree.NewEnvelope(tree.KindAmbiguity, span), Fields: map[string][]tree.Node{}, Children: alternatives}, nil
		},
		File: func(s tree.Span, children []tree.Node, _ []p.Trivia) (tree.Node, error) {
			return tree.NewContainer("file", s, children...), nil
		},
		Error: func(_ string, problem p.Problem) (tree.Node, error) { return nil, fmt.Errorf("parse: %v", problem) },
	}
}

// source is the host token source: lowercase words have kind "word".
type source string

func (s source) Begin() (tree.SourceID, p.Mark) { return "host", p.Mark{} }
func (source) DiscardBefore(int)                {}
func (s source) Read(m p.Mark, _ p.Request) (p.Read, error) {
	i := m.Byte
	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i == len(s) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: i}}, nil
	}
	start := i
	kind := p.TokenKind("punctuation")
	if s[i] >= 'a' && s[i] <= 'z' {
		kind = "word"
		for i < len(s) && s[i] >= 'a' && s[i] <= 'z' {
			i++
		}
	} else {
		i++
	}
	tok := p.Token{Kind: kind, Text: string(s[start:i]), Span: tree.Span{Source: "host", Start: start, End: i}}
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: i}}, nil
}

func parse(t *testing.T, entry p.Rule, register func(map[string]p.Rule) error, input string) (*Node, error) {
	t.Helper()
	rules := map[string]p.Rule{"entry": entry}
	if err := register(rules); err != nil {
		t.Fatal(err)
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders(), p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	file, _, err := engine.Start(source(input), "").Run()
	if err != nil {
		return nil, err
	}
	child, ok := file.Child(0)
	if !ok {
		t.Fatalf("missing root in %#v", file)
	}
	line, ok := child.(*Node)
	if !ok || line.Info().Kind != "Line" {
		t.Fatalf("root = %#v, want Line", child)
	}
	return line, nil
}

func field(t *testing.T, n tree.Node, name string) []tree.Node {
	t.Helper()
	node, ok := n.(*Node)
	if !ok {
		t.Fatalf("got %T, want *Node", n)
	}
	return node.Fields[name]
}

func one(t *testing.T, n tree.Node, name, kind string) *Node {
	t.Helper()
	values := field(t, n, name)
	if len(values) != 1 || values[0].Info().Kind != tree.Kind(kind) {
		t.Fatalf("field %s = %#v, want one %s", name, values, kind)
	}
	return values[0].(*Node)
}

func word(t *testing.T, n tree.Node, name, kind, text string) {
	t.Helper()
	w := one(t, n, name, kind)
	if len(w.Tokens) != 1 || w.Tokens[0].Text != text {
		t.Fatalf("%s tokens = %#v, want %q", kind, w.Tokens, text)
	}
}

func TestPlainReadings(t *testing.T) {
	line, err := parse(t, PlainLine(), PlainRegisterRules, "p t m h l m k .")
	if err != nil {
		t.Fatal(err)
	}
	item := one(t, line, "item", string(tree.KindAmbiguity))
	if len(item.Children) != 2 {
		t.Fatalf("want 2 Item readings, got %d", len(item.Children))
	}
	// Alternative order: the trailing phrase attaches to Item, then to Group.
	first, second := item.Children[0], item.Children[1]
	if first.Info().Kind != "Item" || second.Info().Kind != "Item" {
		t.Fatalf("readings = %q, %q, want Item", first.Info().Kind, second.Info().Kind)
	}
	word(t, first, "tail", "Tail", "t")
	if group := one(t, first, "group", "Group"); len(group.Fields["phrase"]) != 0 {
		t.Fatalf("first reading group has a phrase: %#v", group.Fields)
	}
	one(t, first, "phrase", "Phrase")
	if len(field(t, second, "phrase")) != 0 {
		t.Fatalf("second reading has an Item phrase")
	}
	one(t, one(t, second, "group", "Group"), "phrase", "Phrase")
	if item.Info().Span != first.Info().Span || item.Info().Span != second.Info().Span {
		t.Fatalf("spans differ: %v %v %v", item.Info().Span, first.Info().Span, second.Info().Span)
	}
	if err := tree.Validate(line); err != nil {
		t.Fatal(err)
	}

	// Without a trailing phrase only one reading survives.
	line, err = parse(t, PlainLine(), PlainRegisterRules, "p t m h .")
	if err != nil {
		t.Fatal(err)
	}
	single := one(t, line, "item", "Item")
	word(t, single, "tail", "Tail", "t")
	if len(single.Fields["phrase"]) != 0 {
		t.Fatalf("single reading has a phrase: %#v", single.Fields)
	}

	// The host map decides each word: d is a Head, then a Tail.
	line, err = parse(t, PlainLine(), PlainRegisterRules, "m d d m h .")
	if err != nil {
		t.Fatal(err)
	}
	word(t, one(t, one(t, line, "subject", "Group"), "core", "Core"), "head", "Head", "d")
	word(t, one(t, line, "item", "Item"), "tail", "Tail", "d")

	// A word outside its classes is rejected by the guards.
	if _, err := parse(t, PlainLine(), PlainRegisterRules, "p h m h ."); err == nil {
		t.Fatal("accepted a Head word as Tail")
	}
}

func TestGuardedReadings(t *testing.T) {
	// The Group guard rejects the five-token Group reading, which removes the
	// second Item reading and keeps the first.
	line, err := parse(t, GuardedLine(), GuardedRegisterRules, "p t m h l m k .")
	if err != nil {
		t.Fatal(err)
	}
	item := one(t, line, "item", "Item")
	one(t, item, "phrase", "Phrase")
	if group := one(t, item, "group", "Group"); len(group.Fields["phrase"]) != 0 {
		t.Fatalf("kept reading group has a phrase: %#v", group.Fields)
	}
}
`

func TestAnyofHostBindings(t *testing.T) {
	dir := t.TempDir()
	path := writeAnyofFile(t, dir, "host.prosa", anyofHostGrammar)
	read := func(src string) *Bindings {
		t.Helper()
		b, err := ReadBindings(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	plain := read(anyofHostBindings("Plain", ""))
	guarded := read(anyofHostBindings("Guarded", `{"slot": "\"Group\"", "kind": "\"Group\"", "guard": "maxTokens(2)", "fields": {"core": {"operand": "Core", "shape": "required"}, "phrase": {"operand": "Phrase", "shape": "optional"}}}`))
	plainCode := string(emit(t, compile(t, path, "Line", plain), Options{Package: "host", Bindings: plain}))
	guardedCode := string(emit(t, compile(t, path, "Line", guarded), Options{Package: "host", Bindings: guarded}))
	for _, want := range []string{
		`p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Group"}, p.Make("Group", "Group", p.Seq(`,
		`p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Item"}, p.Make("Item", "Item", p.Seq(`,
		`"PlainGroup", "PlainItem"`,
	} {
		if !strings.Contains(plainCode, want) {
			t.Fatalf("plain host code lacks %s:\n%s", want, plainCode)
		}
	}
	if strings.Contains(plainCode, "p.Guard(p.Make(\"Group\"") {
		t.Fatalf("unguarded Group emitted a guard:\n%s", plainCode)
	}
	if want := `p.Guard(p.Make("Group", "Group", p.Seq(p.Bind("core", p.Ref("GuardedCore")))), maxTokens(2)))`; !strings.Contains(guardedCode, want) {
		t.Fatalf("guarded host code lacks %s:\n%s", want, guardedCode)
	}
	runGenerated(t, map[string]string{"plain.go": plainCode, "guarded.go": guardedCode, "host_test.go": anyofHostRuntime})
}

func TestAnyofHostBindingRules(t *testing.T) {
	dir := t.TempDir()
	path := writeAnyofFile(t, dir, "host.prosa", `anyof Choice = A | A A
node Wrap = Choice | "b"
node Entry = Wrap
`)
	const operands = `"operands": {"A": {"kind": "token", "rule": "p.Tok(p.Word(\"a\"))"}}`
	const slot = `"slot": "\"Choice\"", "kind": "\"Choice\""`
	for _, tc := range []struct {
		name, bindings, selected, policy, want, emitted string
		binding                                         bool
	}{
		{name: "explicit_transparent", bindings: `{"defaultRules": {}, "rules": {"Choice": {}}}`, want: "host.prosa:1 at byte 15: anyof declaration Choice requires a host rule binding with slot and kind", binding: true},
		{name: "default_transparent", bindings: `{"defaultRules": {"transparent": true}}`, want: "anyof declaration Choice requires a host rule binding with slot and kind", binding: true},
		{name: "explicit", bindings: `{"defaultRules": {}, "rules": {"Choice": {` + slot + `}}}`, emitted: `func ProsaChoice() p.Rule {
	return p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Choice"}, p.Make("Choice", "Choice", p.Seq(p.Tok(p.Word("a")))), p.Make("Choice", "Choice", p.Seq(p.Tok(p.Word("a")), p.Tok(p.Word("a")))))
}`},
		{name: "default", bindings: `{"defaultRules": {"slotPrefix": "s.", "kindPrefix": "k."}}`, emitted: `p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "s.Choice"}, p.Make("s.Choice", "k.Choice", p.Seq(p.Tok(p.Word("a"))))`},
		{name: "default_longest", bindings: `{"defaultRules": {"choicePolicy": "longest"}}`, want: "longest choice in Wrap cannot reach anyof declaration"},
		{name: "rule_longest", bindings: `{"defaultRules": {}, "rules": {"Wrap": {"choicePolicy": "longest"}}}`, want: "longest choice in Wrap cannot reach anyof declaration"},
		{name: "global_longest", bindings: `{"defaultRules": {}}`, policy: "longest", want: "longest choice in Wrap cannot reach anyof declaration"},
		{name: "rule_first_over_default_longest", bindings: `{"defaultRules": {"choicePolicy": "longest"}, "rules": {"Wrap": {"choicePolicy": "first"}}}`, emitted: `p.Choose(p.ChoiceSpec{Policy: p.First, Lookahead: 0}, p.Seq(ProsaChoice())`},
		{name: "entry", bindings: `{"defaultRules": {}}`, selected: "Choice", want: "anyof declaration Choice cannot be the entry rule"},
		{name: "lookahead_without_nested_choice", bindings: `{"defaultRules": {}, "rules": {"Choice": {` + slot + `, "choicePolicy": "longest", "lookahead": 2}}}`, emitted: `Slot: "Choice"}`},
		{name: "parameters", bindings: `{"defaultRules": {}, "rules": {"Choice": {` + slot + `, "guard": "accept", "parameters": [{"name": "accept", "type": "func(p.View) bool"}], "arguments": ["func(p.View) bool { return true }"]}}}`, emitted: `func ProsaChoice(accept func(p.View) bool) p.Rule {
	return p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Choice"}, p.Guard(p.Make("Choice", "Choice", p.Seq(p.Tok(p.Word("a")))), accept), p.Guard(p.Make("Choice", "Choice", p.Seq(p.Tok(p.Word("a")), p.Tok(p.Word("a")))), accept))
}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := ReadBindings(strings.NewReader(strings.Replace(tc.bindings, "{", "{"+operands+", ", 1)))
			if err != nil {
				t.Fatal(err)
			}
			selected := tc.selected
			if selected == "" {
				selected = "Entry"
			}
			code, err := Generate(compile(t, path, selected, b), Options{Package: "host", Bindings: b, ChoicePolicy: tc.policy})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got %v, want %q", err, tc.want)
				}
				var bindingErr *BindingError
				if errors.As(err, &bindingErr) != tc.binding {
					t.Fatalf("BindingError = %v, want %v: %v", !tc.binding, tc.binding, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(code), tc.emitted) {
				t.Fatalf("generated code lacks %s:\n%s", tc.emitted, code)
			}
		})
	}

	// expr declarations cannot reference anyof rules with host bindings either.
	exprPath := writeAnyofFile(t, dir, "expr.prosa", `anyof Choice = A | A A
expr Exp = atom Choice
`)
	b, err := ReadBindings(strings.NewReader(`{` + operands + `, "defaultRules": {}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Compile(exprPath, f.Options{Selected: "Exp", External: b.External()}); err == nil || !strings.Contains(err.Error(), "expected token node expr root reference") {
		t.Fatalf("expected expr refusal, got %v", err)
	}
}
