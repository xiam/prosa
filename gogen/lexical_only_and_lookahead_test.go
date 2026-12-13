package gogen

import (
	"errors"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

func importedPaths(t *testing.T, code []byte) []string {
	t.Helper()
	af, err := parser.ParseFile(token.NewFileSet(), "gen.go", code, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse generated Go: %v\n%s", err, code)
	}
	var out []string
	for _, imp := range af.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestLexicalOnlyPureByteScanAndEscapes(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "lex.prosa", `// Control class using visible hex escapes
class Control = "\x00"-"\x1f" | "\x7f"
class Safe = ^@Control
pattern Word = [a-z | A-Z]+
token Ident = Word
token Ctrl = Control+
`)
	prog, err := f.Compile(path, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("Compile lexical-only failed: %v", err)
	}
	code := emit(t, prog, Options{Package: "lexonly", LexicalOnly: true})
	imports := importedPaths(t, code)
	for _, imp := range imports {
		if strings.HasPrefix(imp, "github.com/xiam/leafkit") {
			t.Fatalf("lexical-only output must not import leafkit: %v\n%s", imports, code)
		}
		if imp == "unicode" {
			t.Fatalf("unfolded lexical-only output must not import unicode: %v\n%s", imports, code)
		}
	}
	src := string(code)
	for _, forbidden := range []string{"type Node struct", "func Builders(", "func Tokens(", "func Lexer(", "func Grammar(", "func Parse("} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("lexical-only output must not emit %q:\n%s", forbidden, src)
		}
	}

	// Compile and run the generated pure ByteScan matchers.
	runGenerated(t, map[string]string{
		"rules.go": src,
		"rules_test.go": `package lexonly
import (
	"strings"
	"testing"
	scan "github.com/xiam/bytescan"
)
func TestLexicalOnlyMatchers(t *testing.T) {
	if !ProsaControl()(0x00) || !ProsaControl()(0x1f) || !ProsaControl()(0x7f) {
		t.Fatal("Control class missed control byte")
	}
	if ProsaControl()('a') || ProsaControl()(' ') {
		t.Fatal("Control class matched printable ASCII")
	}
	if !ProsaSafe()('a') || ProsaSafe()(0x00) {
		t.Fatal("Safe class inversion failed")
	}
	sc := scan.New(strings.NewReader("abc\x00\x1f\x7fdef"))
	sc.MustAddRule("IDENT", ProsaIdent())
	sc.MustAddRule("CTRL", ProsaCtrl())
	var got []string
	for {
		tok, err := sc.Next()
		if err != nil {
			break
		}
		got = append(got, string(tok.Type())+":"+tok.Text())
	}
	if len(got) != 3 || got[0] != "IDENT:abc" || got[1] != "CTRL:\x00\x1f\x7f" || got[2] != "IDENT:def" {
		t.Fatalf("unexpected tokens: %q", got)
	}
}
`,
	})

	// Folded lexical-only fragment DOES emit prosaFold and import unicode, still with zero LeafKit imports.
	foldedPath := put(t, dir, "folded.prosa", `class Folded = i[a-z]
token Word = Folded+
`)
	foldedProg, err := f.Compile(foldedPath, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	foldedCode := emit(t, foldedProg, Options{Package: "folded", LexicalOnly: true})
	hasUnicode := false
	for _, imp := range importedPaths(t, foldedCode) {
		if strings.HasPrefix(imp, "github.com/xiam/leafkit") {
			t.Fatalf("folded lexical-only imported leafkit: %s", imp)
		}
		if imp == "unicode" {
			hasUnicode = true
		}
	}
	if !hasUnicode || !strings.Contains(string(foldedCode), "func prosaFold(") {
		t.Fatalf("folded lexical-only missing unicode/prosaFold:\n%s", foldedCode)
	}

	// Reject node/skip declarations and conflicting options in lexical-only mode.
	badNode := put(t, dir, "has_node.prosa", "token T = \"a\"\nnode N = T\n")
	if p, err := f.Compile(badNode, f.Options{LexicalOnly: true}); err == nil {
		if _, err := Generate(p, Options{Package: "bad", LexicalOnly: true}); err == nil || !strings.Contains(err.Error(), "lexical-only mode supports only class, pattern, and token") {
			t.Fatalf("expected lexical-only node rejection, got %v", err)
		}
	}
	badSkip := put(t, dir, "has_skip.prosa", "skip WS = \" \"\ntoken T = \"a\"\n")
	if p, err := f.Compile(badSkip, f.Options{LexicalOnly: true}); err == nil {
		if _, err := Generate(p, Options{Package: "bad", LexicalOnly: true}); err == nil || !strings.Contains(err.Error(), "lexical-only mode supports only class, pattern, and token") {
			t.Fatalf("expected lexical-only skip rejection, got %v", err)
		}
	}
}

func TestLookaheadStandaloneAndHostRuntime(t *testing.T) {
	dir := t.TempDir()
	// Standalone runtime test: single token, literal, and parenthesized alternation lookaheads.
	saPath := put(t, dir, "la_standalone.prosa", `language LA
skip WS = [" " | "\t"]+
token Ident = [a-z]+
token Semi = ";"
node PairTail = &Semi Semi Ident->second
node SingleTail = !Semi Ident->second !("." | "(" | "[")
node Prefix = &("foo" | "baz") Ident->first
root File = Prefix (PairTail | SingleTail)
`)
	saCode := emit(t, compile(t, saPath, "", nil), Options{Package: "lastandalone"})
	runGenerated(t, map[string]string{
		"parser.go": string(saCode),
		"parser_test.go": `package lastandalone
import "testing"
func TestLookaheadStandalone(t *testing.T) {
	// SingleTail matches "foo bar" (Prefix matches &("foo"|"baz") + "foo", SingleTail matches !Semi "bar" !("."|"("|"["))
	if root, err := Parse("ok1", "foo bar"); err != nil || len(root.Children) != 2 {
		t.Fatalf("ok1 failed: %v %v", root, err)
	}
	// PairTail matches "baz ; qux"
	if root, err := Parse("ok2", "baz ; qux"); err != nil || len(root.Children) != 2 {
		t.Fatalf("ok2 failed: %v %v", root, err)
	}
	// Prefix positive alternation rejects "other bar"
	if _, err := Parse("bad_prefix", "other bar"); err == nil {
		t.Fatal("expected rejection for non-matching positive alternation lookahead")
	}
	// SingleTail negative alternation rejects trailing "."
	if _, err := Parse("bad_tail", "foo bar."); err == nil {
		t.Fatal("expected rejection for trailing '.'")
	}
}
`,
	})

	// Host-bound runtime test with Operand.Pattern, LiteralPatterns override,
	// fallback literal matching, positive/negative lookahead, and EOF.
	hostPath := put(t, dir, "la_host.prosa", `node Target = Ident->name !("(" | "[" | ".")
node Guarded = &Ident Target
`)
	hostBindings := &Bindings{
		Prefix: "host",
		Operands: map[string]Operand{
			"Ident": {Kind: "token", Rule: `p.Tok(p.Kind("IDENT"))`, Pattern: `p.Kind("IDENT")`},
		},
		LiteralPatterns: map[string]string{
			"(": `p.Kind("LPAREN")`,
		},
		DefaultRules: &DefaultRules{SlotPrefix: "s:", KindPrefix: "k:"},
	}
	hostCode := emit(t, compile(t, hostPath, "Guarded", hostBindings), Options{Package: "lahost", Bindings: hostBindings})
	if !strings.Contains(string(hostCode), `p.At(p.Kind("IDENT"))`) || !strings.Contains(string(hostCode), `p.Seq(p.Not(p.Kind("LPAREN")), p.Not(p.Word("[")), p.Not(p.Word(".")))`) {
		t.Fatalf("unexpected lookahead lowering:\n%s", hostCode)
	}
	runGenerated(t, map[string]string{
		"host.go": string(hostCode),
		"host_test.go": `package lahost
import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type sliceSrc struct {
	toks []p.Token
}

func (s *sliceSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*sliceSrc) DiscardBefore(int)                {}
func (s *sliceSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte < len(s.toks) {
		tk := s.toks[m.Byte]
		tk.Span = tree.Span{Source: "test", Start: m.Byte, End: m.Byte + 1}
		return p.Read{Status: p.TokenReady, Token: tk, Next: p.Mark{Byte: m.Byte + 1}}, nil
	}
	return p.Read{Status: p.EndOfInput, Next: m}, nil
}

type node struct{ env tree.Envelope }
func (n *node) Info() tree.Envelope        { return n.env }
func (*node) Child(int) (tree.Node, bool)  { return nil, false }

func run(t *testing.T, toks ...p.Token) error {
	t.Helper()
	g := p.Grammar{
		Start: "root",
		Rules: map[string]p.Rule{
			"root": p.Seq(hostGuarded(), p.Opt(p.Tok(p.Kind("TAIL")))),
		},
	}
	eng, err := p.Configure(g, p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) { return &node{env: tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{env: tree.NewEnvelope("file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, p.ErrLimit },
	}, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, status, err := eng.Start(&sliceSrc{toks: toks}, "").Run()
	if err != nil || status != p.Done {
		if err == nil {
			return p.ErrLimit
		}
		return err
	}
	return nil
}

func TestHostLookaheadRuntime(t *testing.T) {
	// Ident followed by EOF passes both &Ident and !("(" | "[" | ".").
	if err := run(t, p.Token{Kind: "IDENT", Text: "foo"}); err != nil {
		t.Fatalf("expected Ident+EOF to pass, got %v", err)
	}
	// Ident followed by non-blocked token passes.
	if err := run(t, p.Token{Kind: "IDENT", Text: "foo"}, p.Token{Kind: "TAIL", Text: ";"}); err != nil {
		t.Fatalf("expected Ident+TAIL to pass, got %v", err)
	}
	// LiteralPatterns override: LPAREN kind blocks even when token text differs from "(".
	if err := run(t, p.Token{Kind: "IDENT", Text: "foo"}, p.Token{Kind: "LPAREN", Text: "OPEN"}); err == nil {
		t.Fatal("expected LiteralPatterns LPAREN override to reject")
	}
	// Fallback literal p.Word("[") blocks on text "[".
	if err := run(t, p.Token{Kind: "IDENT", Text: "foo"}, p.Token{Kind: "TAIL", Text: "["}); err == nil {
		t.Fatal("expected fallback literal '[' to reject")
	}
	// Positive lookahead &Ident rejects non-Ident start and EOF.
	if err := run(t, p.Token{Kind: "TAIL", Text: ";"}); err == nil {
		t.Fatal("expected &Ident to reject non-Ident")
	}
	if err := run(t); err == nil {
		t.Fatal("expected &Ident to reject EOF")
	}
}
`,
	})

	// Host missing Operand.Pattern in lookahead must fail with BindingError.
	badHostBindings := &Bindings{
		Operands:     map[string]Operand{"Ident": {Kind: "token", Rule: `p.Tok(p.Kind("IDENT"))`}},
		DefaultRules: &DefaultRules{},
	}
	var bindErr *BindingError
	if _, err := Generate(compile(t, hostPath, "Guarded", badHostBindings), Options{Package: "bad", Bindings: badHostBindings}); !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "missing host pattern binding for lookahead operand") {
		t.Fatalf("expected BindingError for missing lookahead pattern, got %v", err)
	}
}

func TestLexicalOnlyLiteralDoesNotTriggerHelpersOrUnicode(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "helper_names.prosa", `pattern Plain = "prosaFold("
pattern EmptyText = "prosaEmptyLex("
`)
	prog, err := f.Compile(path, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	code := emit(t, prog, Options{Package: "lithelpers", LexicalOnly: true})
	src := string(code)
	if strings.Contains(src, "func prosaFold(") {
		t.Fatalf("literal text triggered prosaFold helper:\n%s", src)
	}
	if strings.Contains(src, "func prosaEmptyLex(") {
		t.Fatalf("literal text triggered prosaEmptyLex helper:\n%s", src)
	}
	if strings.Contains(src, `"unicode"`) {
		t.Fatalf("literal text triggered unicode import:\n%s", src)
	}
}

func TestLexicalOnlySelectAllowsUnemittedNonLexicalDeclarations(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "mixed.prosa", `token T = "a"
skip WS = " "+
node R = T
`)
	// Selecting T emits only T and succeeds despite unselected WS and R.
	progT, err := f.Compile(path, f.Options{Selected: "T", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	code := emit(t, progT, Options{Package: "mixedlex", LexicalOnly: true})
	src := string(code)
	if !strings.Contains(src, "func ProsaT() scan.Rule") {
		t.Fatalf("missing ProsaT:\n%s", src)
	}
	if strings.Contains(src, "ProsaWS") || strings.Contains(src, "ProsaR") {
		t.Fatalf("emitted unselected declarations:\n%s", src)
	}
	// Selecting WS, R, or omitting -select includes non-lexical kinds in the emission closure and must fail.
	for _, sel := range []string{"WS", "R", ""} {
		prog, err := f.Compile(path, f.Options{Selected: sel, LexicalOnly: true})
		if err != nil {
			t.Fatalf("select %q: unexpected compile error: %v", sel, err)
		}
		if _, err := Generate(prog, Options{Package: "bad", LexicalOnly: true}); err == nil || !strings.Contains(err.Error(), "lexical-only mode supports only class, pattern, and token") {
			t.Fatalf("select %q: expected lexical-only kind error, got %v", sel, err)
		}
	}
}

func TestLookaheadExcludedFromCaptureOperandIdentity(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "la_cap.prosa", "node Guarded = (!Stop Ident)->name\n")
	operands := map[string]Operand{
		"Ident": {Kind: "token", Rule: `p.Tok(p.Kind("IDENT"))`, Pattern: `p.Kind("IDENT")`},
		"Stop":  {Kind: "token", Rule: `p.Tok(p.Kind("STOP"))`, Pattern: `p.Kind("STOP")`},
	}

	// Single-operand binding: fields.name.operand = "Ident" must succeed.
	singleB := &Bindings{
		Operands: operands,
		Rules: map[string]RuleBinding{
			"Guarded": {
				Slot:   `"s:guarded"`,
				Kind:   `"k:guarded"`,
				Fields: map[string]Field{"name": {Shape: "required", Operand: "Ident"}},
			},
		},
	}
	if _, err := Generate(compile(t, path, "Guarded", singleB), Options{Package: "cap1", Bindings: singleB}); err != nil {
		t.Fatalf("expected single operand Ident to pass, got %v", err)
	}

	// FieldOperands set ["Ident"] must succeed.
	setB := &Bindings{
		Operands: operands,
		Rules: map[string]RuleBinding{
			"Guarded": {
				Slot:          `"s:guarded"`,
				Kind:          `"k:guarded"`,
				Fields:        map[string]Field{"name": {Shape: "required"}},
				FieldOperands: map[string][]string{"name": {"Ident"}},
			},
		},
	}
	if _, err := Generate(compile(t, path, "Guarded", setB), Options{Package: "cap2", Bindings: setB}); err != nil {
		t.Fatalf("expected fieldOperands [Ident] to pass, got %v", err)
	}

	// Including lookahead operand "Stop" in fieldOperands must be rejected.
	badSetB := &Bindings{
		Operands: operands,
		Rules: map[string]RuleBinding{
			"Guarded": {
				Slot:          `"s:guarded"`,
				Kind:          `"k:guarded"`,
				Fields:        map[string]Field{"name": {Shape: "required"}},
				FieldOperands: map[string][]string{"name": {"Ident", "Stop"}},
			},
		},
	}
	if _, err := Generate(compile(t, path, "Guarded", badSetB), Options{Package: "capbad", Bindings: badSetB}); err == nil || !strings.Contains(err.Error(), "incompatible capture name") {
		t.Fatalf("expected incompatible capture error when Stop is listed in fieldOperands, got %v", err)
	}
}

func TestLookaheadZeroProgressProofs(t *testing.T) {
	dir := t.TempDir()
	// 1. Zero-progress recursion through lookahead must be rejected.
	recPath := put(t, dir, "la_rec.prosa", `language Rec
token T = "a"
root R = &T R | T
`)
	if _, err := Generate(compile(t, recPath, "", nil), Options{Package: "bad"}); err == nil || !strings.Contains(err.Error(), "zero-progress") {
		t.Fatalf("expected zero-progress recursion error, got %v", err)
	}

	// 2. Non-consuming expr atom using lookahead only must be rejected.
	exprPath := put(t, dir, "la_expr.prosa", `language BadExpr
token T = "a"
expr E = {
    atom &T;
    infix left 10 "+" as Add;
}
root R = E
`)
	if _, err := Generate(compile(t, exprPath, "", nil), Options{Package: "bad"}); err == nil || !strings.Contains(err.Error(), "expression atom must consume at least one token") {
		t.Fatalf("expected non-consuming atom error, got %v", err)
	}

	// 3. Repetition over lookahead-only operand must be rejected.
	repPath := put(t, dir, "la_rep.prosa", `language BadRep
token T = "a"
root R = (&T)+ T
`)
	if _, err := Generate(compile(t, repPath, "", nil), Options{Package: "bad"}); err == nil || !strings.Contains(err.Error(), "possibly non-consuming") {
		t.Fatalf("expected non-consuming repetition error, got %v", err)
	}

	// 4. exactToken counts lookahead as 0 tokens consumed.
	exactPath := put(t, dir, "la_exact.prosa", "node Good = &Other Num\nnode Bad = &Num\n")
	exactB := &Bindings{
		Operands: map[string]Operand{
			"Num":   {Kind: "token", Rule: `p.Tok(p.Kind("NUM"))`, Pattern: `p.Kind("NUM")`},
			"Other": {Kind: "token", Rule: `p.Tok(p.Kind("OTHER"))`, Pattern: `p.Kind("OTHER")`},
		},
		Rules: map[string]RuleBinding{
			"Good": {ExactToken: "Num"},
			"Bad":  {ExactToken: "Num"},
		},
	}
	if _, err := Generate(compile(t, exactPath, "Good", exactB), Options{Package: "bad", Bindings: exactB}); err == nil || !strings.Contains(err.Error(), "Bad must consume exactly one Num token") {
		t.Fatalf("expected exactToken error on Bad, got %v", err)
	}
}
