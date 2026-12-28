package lemonimport

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod walking upward from %s", dir)
		}
		dir = parent
	}
}

func runGeneratedGoTest(t *testing.T, pkg, prosaSrc, root string, extTokens []string, choicePolicy, testGoSrc string) {
	t.Helper()
	if choicePolicy == "" {
		choicePolicy = "longest"
	}
	bindingsJSON, err := GenerateTokenBindings(extTokens, choicePolicy)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := gogen.ReadBindings(bytes.NewReader(bindingsJSON))
	if err != nil {
		t.Fatalf("ReadBindings failed: %v", err)
	}
	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "grammar.prosa")
	if err := os.WriteFile(prosaPath, []byte(prosaSrc), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := fragments.CompileFragment(prosaPath, root, bindings.External())
	if err != nil {
		t.Fatalf("CompileFragment failed: %v\n%s", err, prosaSrc)
	}
	code, err := gogen.Generate(prog, gogen.Options{
		Package:      pkg,
		EntryRule:    root,
		Bindings:     bindings,
		ChoicePolicy: choicePolicy,
	})
	if err != nil {
		t.Fatalf("gogen.Generate failed: %v\n%s", err, prosaSrc)
	}

	modRoot := findRepoRoot(t)
	runDir := filepath.Join(dir, "runpkg")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	goMod := fmt.Sprintf("module %s\n\ngo 1.23\n\nrequire (\n\tgithub.com/xiam/bytescan v0.7.0\n\tgithub.com/xiam/leafkit v0.1.1\n\tgithub.com/xiam/prosa v0.0.0\n)\n\nreplace github.com/xiam/prosa => %s\n", pkg, modRoot)
	if err := os.WriteFile(filepath.Join(runDir, "go.mod"), []byte(goMod), 0600); err != nil {
		t.Fatal(err)
	}
	if sumBytes, err := os.ReadFile(filepath.Join(modRoot, "go.sum")); err == nil {
		_ = os.WriteFile(filepath.Join(runDir, "go.sum"), sumBytes, 0600)
	}
	if err := os.WriteFile(filepath.Join(runDir, "parser_gen.go"), code, 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(code), "func ProsaRegisterRules(") {
		stub := fmt.Sprintf("package %s\n\nimport p \"github.com/xiam/leafkit/parser\"\n\nfunc ProsaRegisterRules(map[string]p.Rule) error { return nil }\n", pkg)
		if err := os.WriteFile(filepath.Join(runDir, "register_stub_test.go"), []byte(stub), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(runDir, "parser_test.go"), []byte(testGoSrc), 0600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-v", "-count=1", ".")
	cmd.Dir = runDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated Go test failed: %v\n--- output ---\n%s\n--- prosa ---\n%s", err, out, prosaSrc)
	}
}

func buildRecognitionHarness(pkg, root string, accept, reject [][]string) string {
	var tb strings.Builder
	fmt.Fprintf(&tb, `package %s

import (
	"fmt"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type node struct{ env tree.Envelope }
func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(int) (tree.Node, bool) { return nil, false }

type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func runStream(t *testing.T, kinds []string) error {
	t.Helper()
	toks := make([]p.Token, len(kinds))
	for i, k := range kinds {
		toks[i] = p.Token{Kind: p.TokenKind(k), Text: k, Span: tree.Span{Source: "test", Start: i, End: i + 1}}
	}
	rules := map[string]p.Rule{"entry": Prosa%s()}
	if err := ProsaRegisterRules(rules); err != nil {
		t.Fatal(err)
	}
	builders := p.Builders[*node]{
		Node:  func(b p.Build[*node]) (*node, error) { return &node{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File:  func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse: %%v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = engine.Start(&tokSrc{toks}, "").Run()
	return err
}

func TestRecognition(t *testing.T) {
`, pkg, root)
	for _, seq := range accept {
		fmt.Fprintf(&tb, "\tif err := runStream(t, %#v); err != nil { t.Fatalf(\"root %s rejected valid %%v: %%v\", %#v, err) }\n", seq, root, seq)
	}
	for _, seq := range reject {
		fmt.Fprintf(&tb, "\tif err := runStream(t, %#v); err == nil { t.Fatalf(\"root %s accepted invalid %%v\", %#v) }\n", seq, root, seq)
	}
	tb.WriteString("}\n")
	return tb.String()
}

func verifyGeneratedRecognition(t *testing.T, lemonSrc string, opts ConvertOptions, accept, reject [][]string) {
	t.Helper()
	res, err := parseAndConvert(lemonSrc, opts)
	if err != nil {
		t.Fatalf("Convert failed: %v\nsrc:\n%s", err, lemonSrc)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable result, got %+v", res.Report)
	}
	root := res.Report.Roots[0]
	harness := buildRecognitionHarness("recog", root, accept, reject)
	runGeneratedGoTest(t, "recog", res.Prosa, root, res.Report.ExternalTokens, res.Report.ChoicePolicy, harness)
}

func parseAndConvert(src string, opts ConvertOptions) (ConvertResult, error) {
	return parseWithDefinesAndConvert(src, ParseOptions{Filename: "test.y"}, opts)
}

func parseWithDefinesAndConvert(src string, popts ParseOptions, opts ConvertOptions) (ConvertResult, error) {
	g, err := ParseWithOptions(src, popts)
	if err != nil {
		return ConvertResult{}, err
	}
	return Convert(g, opts)
}

func exprTreeHarness(root, exprTokenKind string) string {
	return fmt.Sprintf(`package exprtest

import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	kind     string
	tokens   []p.Token
	fields   map[string][]*astNode
	fieldTok map[string][]p.Token
	children []*astNode
}
func (n *astNode) Info() tree.Envelope { return tree.NewEnvelope(tree.Kind(n.kind), tree.Span{}) }
func (n *astNode) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.children) { return nil, false }
	return n.children[i], true
}

type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func parseSeq(t *testing.T, items ...[2]string) (*astNode, error) {
	t.Helper()
	toks := make([]p.Token, len(items))
	for i, it := range items {
		toks[i] = p.Token{Kind: p.TokenKind(it[0]), Text: it[1], Span: tree.Span{Source: "test", Start: i, End: i + 1}}
	}
	rules := map[string]p.Rule{"entry": Prosa%s()}
	if err := ProsaRegisterRules(rules); err != nil {
		t.Fatal(err)
	}
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			n := &astNode{
				kind:     string(b.Kind),
				fields:   map[string][]*astNode{},
				fieldTok: map[string][]p.Token{},
			}
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				n.tokens = append(n.tokens, tk)
			}
			for _, f := range b.Fields {
				n.fields[f.Name] = append(n.fields[f.Name], f.Nodes...)
				n.children = append(n.children, f.Nodes...)
				for i := 0; i < f.Tokens.Len(); i++ {
					tk, _ := f.Tokens.At(i)
					n.fieldTok[f.Name] = append(n.fieldTok[f.Name], tk)
				}
			}
			return n, nil
		},
		File:  func(sp tree.Span, ch []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{kind: "$file", children: ch}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("parse: %%v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	file, _, err := engine.Start(&tokSrc{toks}, "").Run()
	if err != nil {
		return nil, err
	}
	if len(file.children) == 0 {
		return nil, nil
	}
	return file.children[0], nil
}

func showExpr(n *astNode) string {
	if n == nil {
		return "<nil>"
	}
	if len(n.fieldTok["operator"]) > 0 && len(n.fields["operand"]) == 1 {
		return fmt.Sprintf("%%s(%%s)", n.fieldTok["operator"][0].Text, showExpr(n.fields["operand"][0]))
	}
	// Transparent non-operator wrapper (like start -> expr, or expr__atom -> ATOM)
	if len(n.fieldTok["operator"]) > 0 && len(n.fields["left"]) == 1 {
		op := n.fieldTok["operator"][0].Text
		var rhs *astNode
		if len(n.fields["right"]) == 1 {
			rhs = n.fields["right"][0]
		} else if len(n.fields["suffix"]) == 1 {
			rhs = n.fields["suffix"][0]
		}
		if rhs != nil {
			return fmt.Sprintf("%%s(%%s, %%s)", op, showExpr(n.fields["left"][0]), showExpr(rhs))
		}
	}
	if len(n.children) == 1 && len(n.tokens) == 0 {
		return showExpr(n.children[0])
	}
	if len(n.children) == 1 && len(n.tokens) == 1 && n.tokens[0].Kind != %q {
		// Postfix tail wrapper where lead operator precedes inner expr (e.g. LOW HIGH expr)
		return showExpr(n.children[0])
	}
	if len(n.tokens) == 1 && len(n.children) == 0 {
		return n.tokens[0].Text
	}
	var parts []string
	for _, c := range n.children {
		parts = append(parts, showExpr(c))
	}
	return fmt.Sprintf("%%s(%%s)", n.kind, strings.Join(parts, ", "))
}
`, root, exprTokenKind)
}

// Verification 1: Context-sensitive %fallback (direct shifts + default reduction + explicit error).
func TestFallbackDirectDefaultAndExplicitError(t *testing.T) {
	t.Run("direct-shifts", func(t *testing.T) {
		const src = `
%fallback NAME KW.
start ::= KW A.
start ::= NAME B.
start ::= AFTER NAME.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"KW", "A"},
				{"AFTER", "KW"},
				{"NAME", "B"},
				{"AFTER", "NAME"},
			},
			[][]string{
				{"KW", "B"},
				{"KW"},
				{"AFTER", "A"},
			},
		)
	})

	t.Run("competing-default-reduction", func(t *testing.T) {
		const src = `
%fallback NAME KW.
start ::= prefix KW A.
start ::= OPEN NAME B.
prefix ::= OPEN.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "KW", "B"},
				{"OPEN", "NAME", "B"},
			},
			[][]string{
				{"OPEN", "KW", "A"},
				{"OPEN", "A"},
			},
		)
	})

	t.Run("explicit-nonassoc-error-blocks-fallback-expr", func(t *testing.T) {
		const src = `
%fallback NAME EQ.
%nonassoc EQ.
%left NAME.
start ::= expr.
expr ::= expr EQ expr.
expr ::= expr NAME expr.
expr ::= ATOM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"ATOM", "EQ", "ATOM"},
				{"ATOM", "EQ", "ATOM", "NAME", "ATOM"},
			},
			[][]string{
				{"ATOM", "EQ", "ATOM", "EQ", "ATOM"},
			},
		)
	})

	t.Run("explicit-nonassoc-error-blocks-fallback-nonexpr", func(t *testing.T) {
		const src = `
%nonassoc EQ.
%left NAME.
%fallback NAME EQ.
start ::= prefix EQ A.
start ::= OPEN EQ C.
start ::= OPEN NAME B.
prefix ::= OPEN. [EQ]
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "NAME", "B"},
			},
			[][]string{
				{"OPEN", "EQ", "B"},
				{"OPEN", "EQ", "A"},
				{"OPEN", "EQ", "C"},
			},
		)
	})
}

func TestFallbackAcrossReductionChains(t *testing.T) {
	for _, tc := range []struct {
		name, src   string
		extraAccept [][]string
	}{
		{
			name: "direct",
			src: `%fallback KW ALT.
start ::= prefix KW A.
start ::= OPEN ALT B.
prefix ::= OPEN.
`,
		},
		{
			name: "nested",
			src: `%fallback KW ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
wrapper ::= prefix.
prefix ::= OPEN.
`,
		},
		{
			name: "separate-call-context",
			src: `%fallback KW MID.
%fallback MID ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
start ::= X wrapper KW C.
wrapper ::= middle.
middle ::= prefix.
prefix ::= OPEN.
`,
			extraAccept: [][]string{{"OPEN", "MID", "A"}, {"X", "OPEN", "ALT", "C"}},
		},
		{
			name: "nullable",
			src: `%fallback KW ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
wrapper ::= OPEN opt.
opt ::= middle.
middle ::= .
`,
		},
		{
			name: "recursive-list",
			src: `%fallback KW ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
wrapper ::= wrapper SEP.
wrapper ::= prefix.
prefix ::= OPEN.
`,
			extraAccept: [][]string{{"OPEN", "SEP", "ALT", "A"}, {"OPEN", "SEP", "SEP", "KW", "A"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accept := [][]string{{"OPEN", "KW", "A"}, {"OPEN", "ALT", "B"}}
			reject := [][]string{{"OPEN", "ALT", "A"}, {"OPEN", "KW", "B"}}
			verifyGeneratedRecognition(t, tc.src, ConvertOptions{}, append(accept, tc.extraAccept...), reject)
		})
	}
}

func TestFallbackAcrossReductionChainsFailsClosed(t *testing.T) {
	const shared = `%fallback KW ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
`
	for _, tc := range []struct {
		name, grammar, diagnostic string
	}{
		{
			name: "list-reduction",
			grammar: `wrapper ::= seq.
seq ::= seq SEP.
seq ::= OPEN.
`,
			diagnostic: "cannot preserve blocked reduction of list seq on token ALT",
		},
		{
			name: "expression-boundary",
			grammar: `%left PLUS.
wrapper ::= expr.
expr ::= expr PLUS expr.
expr ::= OPEN.
`,
			diagnostic: "FOLLOW(expr) token ALT cannot be preserved",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseWithDefinesAndConvert(shared+tc.grammar, ParseOptions{Filename: "fallback.y"}, ConvertOptions{})
			var sourceErr *SourceError
			if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "fallback.y" || sourceErr.Pos.Line == 0 || sourceErr.Pos.Col == 0 || !strings.Contains(sourceErr.Msg, tc.diagnostic) {
				t.Fatalf("got %v, want a source-located error containing %q", err, tc.diagnostic)
			}
			if res.Prosa != "" {
				t.Fatalf("conversion returned parser output after an error: %s", res.Prosa)
			}
		})
	}
}

func TestSoleNonassocReductionBecomesDefault(t *testing.T) {
	const src = `%nonassoc ALT.
start ::= wrapper ALT C.
start ::= OPEN ALT B.
wrapper ::= prefix.
prefix ::= OPEN. [ALT]
`
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"OPEN", "ALT", "C"}},
		[][]string{{"OPEN", "ALT", "B"}},
	)
}

func TestNonassocWithCompetingDefaultFailsClosed(t *testing.T) {
	const src = `%nonassoc ALT.
start ::= prefix ALT C.
start ::= OPEN ALT B.
start ::= other X.
start ::= other Y.
prefix ::= OPEN. [ALT]
other ::= OPEN.
`
	res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "conflict.y"}, ConvertOptions{})
	var sourceErr *SourceError
	if !errors.As(err, &sourceErr) || sourceErr.Pos.Line != 6 ||
		!strings.Contains(sourceErr.Msg, "non-default reduction") {
		t.Fatalf("want source-located compression error, got %v", err)
	}
	if res.Prosa != "" || res.Report.Compilable {
		t.Fatal("generated output for an unrepresentable action pair")
	}
}

func TestFallbackWithLemonAutoReduce(t *testing.T) {
	const src = `%nonassoc ALT.
%fallback KW ALT.
start ::= wrapper KW A.
start ::= OPEN ALT B.
start ::= wrapper ALT C.
start ::= X OPEN ALT D.
wrapper ::= prefix.
prefix ::= OPEN. [ALT]
`
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"OPEN", "KW", "A"}, {"OPEN", "ALT", "C"}, {"X", "OPEN", "ALT", "D"}},
		[][]string{{"OPEN", "ALT", "B"}, {"OPEN", "ALT", "A"}, {"OPEN", "KW", "C"}},
	)
}

// Verification 2: Lemon FindRulePrecedences (leftmost vs Bison rightmost, [TOKEN], %nonassoc),
// %token_class shift/reduce split precedence, ordinary-terminal S/R, and R/R precedence.
func TestLemonPrecedenceTokenClassAndNonExprConflicts(t *testing.T) {
	t.Run("leftmost-vs-bison-rightmost-and-explicit-override", func(t *testing.T) {
		const implicitSrc = `
%left LOW.
%left MED.
%left HIGH.
start ::= expr.
expr ::= expr LOW HIGH expr.
expr ::= expr MED expr.
expr ::= ATOM.
`
		res, err := parseAndConvert(implicitSrc, ConvertOptions{})
		if err != nil {
			t.Fatalf("implicit Convert failed: %v", err)
		}
		testCode := exprTreeHarness(res.Report.Roots[0], "ATOM") + `
func TestLemonLeftmost(t *testing.T) {
	// Lemon: LOW HIGH has rule prec LOW(1) < MED(2), so MED shifts tighter -> a LOW (b MED c).
	n1, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"LOW", "LOW"}, [2]string{"HIGH", "HIGH"}, [2]string{"ATOM", "b"}, [2]string{"MED", "MED"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n1); got != "LOW(a, MED(b, c))" {
		t.Fatalf("got %s, want LOW(a, MED(b, c))", got)
	}
	// MED(2) > LOW(1), so MED reduces first -> LOW(MED(a, b), c).
	n2, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"MED", "MED"}, [2]string{"ATOM", "b"}, [2]string{"LOW", "LOW"}, [2]string{"HIGH", "HIGH"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n2); got != "LOW(MED(a, b), c)" {
		t.Fatalf("got %s, want LOW(MED(a, b), c)", got)
	}
}
`
		runGeneratedGoTest(t, "exprtest", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, testCode)

		// Now override with [HIGH]: rule prec HIGH(3) > MED(2) -> MED(LOW(a, b), c)!
		const overrideSrc = `
%left LOW.
%left MED.
%left HIGH.
start ::= expr.
expr ::= expr LOW HIGH expr. [HIGH]
expr ::= expr MED expr.
expr ::= ATOM.
`
		resOv, err := parseAndConvert(overrideSrc, ConvertOptions{})
		if err != nil {
			t.Fatalf("override Convert failed: %v", err)
		}
		testCodeOv := exprTreeHarness(resOv.Report.Roots[0], "ATOM") + `
func TestLemonExplicitOverride(t *testing.T) {
	n1, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"LOW", "LOW"}, [2]string{"HIGH", "HIGH"}, [2]string{"ATOM", "b"}, [2]string{"MED", "MED"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n1); got != "MED(LOW(a, b), c)" {
		t.Fatalf("got %s, want MED(LOW(a, b), c)", got)
	}
	// Shift precedence of LOW HIGH is still LOW(1) < MED(2), so MED reduces before LOW shifts.
	n2, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"MED", "MED"}, [2]string{"ATOM", "b"}, [2]string{"LOW", "LOW"}, [2]string{"HIGH", "HIGH"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n2); got != "LOW(MED(a, b), c)" {
		t.Fatalf("got %s, want LOW(MED(a, b), c)", got)
	}
}
`
		runGeneratedGoTest(t, "exprtest", resOv.Prosa, resOv.Report.Roots[0], resOv.Report.ExternalTokens, resOv.Report.ChoicePolicy, testCodeOv)
	})

	t.Run("token-class-ops-vs-MED-all-three-trees", func(t *testing.T) {
		const src = `
%left LOW.
%left MED.
%left HIGH.
%token_class ops LOW HIGH.
start ::= expr.
expr ::= expr ops expr.
expr ::= expr MED expr.
expr ::= ATOM.
`
		res, err := parseAndConvert(src, ConvertOptions{})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		testCode := exprTreeHarness(res.Report.Roots[0], "ATOM") + `
func TestTokenClassSplitTrees(t *testing.T) {
	cases := []struct {
		toks [][2]string
		want string
	}{
		{
			toks: [][2]string{{"ATOM", "a"}, {"HIGH", "HIGH"}, {"ATOM", "b"}, {"MED", "MED"}, {"ATOM", "c"}},
			want: "HIGH(a, MED(b, c))",
		},
		{
			toks: [][2]string{{"ATOM", "a"}, {"MED", "MED"}, {"ATOM", "b"}, {"HIGH", "HIGH"}, {"ATOM", "c"}},
			want: "MED(a, HIGH(b, c))",
		},
		{
			toks: [][2]string{{"ATOM", "a"}, {"MED", "MED"}, {"ATOM", "b"}, {"LOW", "LOW"}, {"ATOM", "c"}},
			want: "LOW(MED(a, b), c)",
		},
		{
			toks: [][2]string{{"ATOM", "a"}, {"HIGH", "HIGH"}, {"ATOM", "b"}, {"HIGH", "HIGH"}, {"ATOM", "c"}},
			want: "HIGH(a, HIGH(b, c))",
		},
		{
			toks: [][2]string{{"ATOM", "a"}, {"HIGH", "HIGH"}, {"ATOM", "b"}, {"LOW", "LOW"}, {"ATOM", "c"}},
			want: "LOW(HIGH(a, b), c)",
		},
	}
	for i, tc := range cases {
		n, err := parseSeq(t, tc.toks...)
		if err != nil { t.Fatalf("case %d unexpected error: %v", i, err) }
		if got := showExpr(n); got != tc.want {
			t.Fatalf("case %d: got %s, want %s", i, got, tc.want)
		}
	}
}
`
		runGeneratedGoTest(t, "exprtest", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, testCode)
	})

	t.Run("nonassoc-chain-and-split-nonassoc", func(t *testing.T) {
		const src = `
%nonassoc EQ.
%left HIGH.
%token_class cmp EQ HIGH.
start ::= expr.
expr ::= expr cmp expr.
expr ::= ATOM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"ATOM", "EQ", "ATOM"},
				{"ATOM", "HIGH", "ATOM"},
				{"ATOM", "EQ", "ATOM", "HIGH", "ATOM"},
			},
			[][]string{
				{"ATOM", "EQ", "ATOM", "EQ", "ATOM"},
				{"ATOM", "HIGH", "ATOM", "EQ", "ATOM"},
			},
		)
	})

	t.Run("ordinary-terminal-shift-reduce-reduce-wins", func(t *testing.T) {
		const src = `
%left T.
%left HIGH.
start ::= OPEN op X.
start ::= prefix T.
start ::= ALT op X.
op ::= T.
op ::= U.
prefix ::= OPEN. [HIGH]
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "T"},
				{"OPEN", "U", "X"},
				{"ALT", "T", "X"},
				{"ALT", "U", "X"},
			},
			[][]string{
				{"OPEN", "T", "X"},
				{"OPEN", "U"},
			},
		)
	})

	t.Run("ordinary-terminal-shift-reduce-shift-wins", func(t *testing.T) {
		const src = `
%left LOW.
%left T.
start ::= OPEN op X.
start ::= prefix T.
start ::= ALT op X.
op ::= T.
op ::= U.
prefix ::= OPEN. [LOW]
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "T", "X"},
				{"OPEN", "U", "X"},
				{"ALT", "T", "X"},
			},
			[][]string{
				{"OPEN", "T"},
			},
		)
	})

	t.Run("reduce-reduce-precedence-nonexpr", func(t *testing.T) {
		const src = `
%left LOW.
%left HIGH.
start ::= first END.
start ::= second END.
first ::= ITEM. [LOW]
second ::= ITEM. [HIGH]
`
		res, err := parseAndConvert(src, ConvertOptions{})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		testCode := fmt.Sprintf(`package rrtest

import (
	"fmt"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type node struct {
	kind     string
	children []*node
}
func (n *node) Info() tree.Envelope { return tree.NewEnvelope(tree.Kind(n.kind), tree.Span{}) }
func (n *node) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.children) { return nil, false }
	return n.children[i], true
}
type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func TestRRWinnerIsSecond(t *testing.T) {
	toks := []p.Token{
		{Kind: "ITEM", Text: "ITEM", Span: tree.Span{Source: "test", Start: 0, End: 1}},
		{Kind: "END", Text: "END", Span: tree.Span{Source: "test", Start: 1, End: 2}},
	}
	rules := map[string]p.Rule{"entry": Prosa%s()}
	if err := ProsaRegisterRules(rules); err != nil { t.Fatal(err) }
	builders := p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) {
			n := &node{kind: string(b.Kind)}
			for _, f := range b.Fields { n.children = append(n.children, f.Nodes...) }
			return n, nil
		},
		File:  func(sp tree.Span, ch []*node, _ []p.Trivia) (*node, error) { return &node{kind: "$file", children: ch}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse: %%v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	file, _, err := engine.Start(&src{toks}, "").Run()
	if err != nil { t.Fatal(err) }
	rootNode := file.children[0]
	if len(rootNode.children) != 1 || rootNode.children[0].kind != "second" {
		t.Fatalf("expected second child from higher-precedence [HIGH] rule, got %%+v", rootNode.children)
	}
}
`, res.Report.Roots[0])
		runGeneratedGoTest(t, "rrtest", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, testCode)
	})
}

// Verification 3: Entry selection (%start_symbol, %start_symbol {name}, -roots, dotted error).
func TestEntrySelectionPriority(t *testing.T) {
	const src = `
%start_symbol entry
first_rule ::= FIRST_ONLY.
entry ::= ENTRY_ONLY.
`
	// Default uses %start_symbol entry
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"ENTRY_ONLY"}},
		[][]string{{"FIRST_ONLY"}},
	)
	// Braced %start_symbol {entry}
	const braced = `
%start_symbol {entry}
first_rule ::= FIRST_ONLY.
entry ::= ENTRY_ONLY.
`
	verifyGeneratedRecognition(t, braced, ConvertOptions{},
		[][]string{{"ENTRY_ONLY"}},
		[][]string{{"FIRST_ONLY"}},
	)
	// Explicit -roots overrides %start_symbol
	verifyGeneratedRecognition(t, src, ConvertOptions{Roots: []string{"first_rule"}},
		[][]string{{"FIRST_ONLY"}},
		[][]string{{"ENTRY_ONLY"}},
	)
	// Dotted %start_symbol fails closed with file:line:col
	_, err := parseWithDefinesAndConvert("%start_symbol entry.\nentry ::= TOK.\n", ParseOptions{Filename: "dot.y"}, ConvertOptions{})
	var se *SourceError
	if !errors.As(err, &se) || se.Pos.Line != 1 || !strings.Contains(se.Error(), "dot.y:1:") {
		t.Fatalf("expected SourceError on dotted %%start_symbol, got %v", err)
	}
}

// Verification 4: Conditionals (-D), empty rules, metadata reporting, and fail-closed diagnostics.
func TestConditionalsMetadataAndFailClosedDiagnostics(t *testing.T) {
	t.Run("conditionals-ifdef-ifndef-nested", func(t *testing.T) {
		const src = `
%token_type {int}
%default_type {int}
%type start {int}
%destructor start { free($$); }
%default_destructor { free($$); }
%token_destructor { free($$); }
%extra_argument {void *ctx}
%extra_context {void *ctx2}
%name custom_parse
%token_prefix TOK_
%include { /* c header */ }
%code { /* c trailer */ }
%syntax_error { abort(); }
%parse_accept { }
%parse_failure { }
%stack_overflow { }
%stack_size 256

%ifdef USE_OPT_B
  start ::= opt_empty B(b_alias). { /* action { nested } */ }
%ifdef ENABLE_BAD
    %wildcard ANY.
    bad ::= OPEN error CLOSE.
%endif
%else
  start ::= opt_empty A(a_alias). { /* "str }" */ }
%endif
opt_empty ::= .
`
		// Without -D: selects %else branch (A), skips %wildcard/error inside disabled %ifdef.
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{{"A"}},
			[][]string{{"B"}},
		)

		// With -D USE_OPT_B: selects %ifdef USE_OPT_B branch (B), skips inner disabled %ifdef ENABLE_BAD.
		gB, err := ParseWithOptions(src, ParseOptions{Filename: "cond.y", Defines: []string{"USE_OPT_B"}})
		if err != nil {
			t.Fatalf("ParseWithOptions USE_OPT_B failed: %v", err)
		}
		resB, err := Convert(gB, ConvertOptions{})
		if err != nil {
			t.Fatalf("Convert USE_OPT_B failed: %v", err)
		}
		verifyGeneratedRecognition(t, src, ConvertOptions{Roots: resB.Report.Roots},
			[][]string{{"A"}}, // verifyGeneratedRecognition calls Parse without defines cleanly
			nil,
		)
		// Verify with-D USE_OPT_B generated parser accepts B and rejects A!
		runGeneratedGoTest(t, "condb", resB.Prosa, resB.Report.Roots[0], resB.Report.ExternalTokens, resB.Report.ChoicePolicy, `package condb
import (
	"fmt"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type node struct{ env tree.Envelope }
func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(int) (tree.Node, bool) { return nil, false }
type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func TestCondB(t *testing.T) {
	rules := map[string]p.Rule{"entry": Prosa`+resB.Report.Roots[0]+`()}
	if err := ProsaRegisterRules(rules); err != nil { t.Fatal(err) }
	builders := p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) { return &node{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("%v", prob) },
	}
	eng, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	if _, _, err := eng.Start(&src{[]p.Token{{Kind: "B", Text: "B", Span: tree.Span{Source: "test", Start: 0, End: 1}}}}, "").Run(); err != nil {
		t.Fatalf("expected B accepted with -D USE_OPT_B: %v", err)
	}
	if _, _, err := eng.Start(&src{[]p.Token{{Kind: "A", Text: "A", Span: tree.Span{Source: "test", Start: 0, End: 1}}}}, "").Run(); err == nil {
		t.Fatal("expected A rejected with -D USE_OPT_B")
	}
}
`)

		// Verify metadata report fields cleanly populated!
		if len(resB.Report.Directives) != 17 || resB.Report.StrippedAliases != 1 || resB.Report.StrippedActions != 1 {
			t.Fatalf("unexpected metadata summary: directives=%d aliases=%d actions=%d",
				len(resB.Report.Directives), resB.Report.StrippedAliases, resB.Report.StrippedActions)
		}
		if len(resB.Report.Defines) != 1 || resB.Report.Defines[0] != "USE_OPT_B" {
			t.Fatalf("unexpected Defines: %v", resB.Report.Defines)
		}
	})

	t.Run("fail-closed-wildcard", func(t *testing.T) {
		const src = "start ::= A.\n%wildcard ANY.\n"
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "wild.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || se.Pos.Line != 2 || se.Pos.Col != 1 || !strings.HasPrefix(err.Error(), "wild.y:2:1:") {
			t.Fatalf("expected wild.y:2:1 SourceError, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on %%wildcard error, got %q", res.Prosa)
		}
	})

	t.Run("fail-closed-active-error-symbol", func(t *testing.T) {
		const src = "start ::= OPEN error CLOSE.\nstart ::= OPEN ITEM CLOSE.\nstart ::= BAD.\n"
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "recov.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || se.Pos.Line != 1 || se.Pos.Col != 16 || !strings.HasPrefix(err.Error(), "recov.y:1:16:") {
			t.Fatalf("expected recov.y:1:16 SourceError at error symbol, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on active error rule, got %q", res.Prosa)
		}
	})

	t.Run("fail-closed-unresolved-shift-reduce", func(t *testing.T) {
		const src = `
start ::= OPEN op X.
start ::= prefix T.
start ::= prefix Z.
start ::= ALT op X.
op ::= T.
op ::= U.
prefix ::= OPEN.
`
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "sr.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(se.Error(), "shift/reduce") || se.Pos.File != "sr.y" || se.Pos.Line <= 0 || se.Pos.Col <= 0 {
			t.Fatalf("expected file:line:col unresolved shift/reduce SourceError, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on unresolved S/R, got %q", res.Prosa)
		}
	})

	t.Run("fail-closed-overlapping-token-class-shift-shift", func(t *testing.T) {
		const src = `
%token_class ops LOW HIGH.
start ::= ops X.
start ::= HIGH Y.
`
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "ss.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(se.Error(), "shift/shift") || se.Pos.File != "ss.y" || se.Pos.Line <= 0 || se.Pos.Col <= 0 {
			t.Fatalf("expected file:line:col unresolved shift/shift SourceError, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on SSCONFLICT, got %q", res.Prosa)
		}
	})

	t.Run("fail-closed-unresolved-reduce-reduce", func(t *testing.T) {
		const src = `
%left EQ.
start ::= first END.
start ::= second END.
first ::= ITEM. [EQ]
second ::= ITEM. [EQ]
`
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "rr.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(se.Error(), "reduce/reduce") || se.Pos.File != "rr.y" || se.Pos.Line <= 0 {
			t.Fatalf("expected file:line:col unresolved reduce/reduce SourceError, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on unresolved R/R, got %q", res.Prosa)
		}
	})

	t.Run("fail-closed-eof-guard", func(t *testing.T) {
		const src = `
%left LOW.
%left HIGH.
start ::= first.
start ::= second.
first ::= ITEM. [LOW]
second ::= ITEM. [HIGH]
`
		res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "eof.y"}, ConvertOptions{})
		var se *SourceError
		if !errors.As(err, &se) || !strings.Contains(err.Error(), "$eof") || se.Pos.File != "eof.y" || se.Pos.Line <= 0 {
			t.Fatalf("expected file:line:col $eof boundary SourceError, got %v", err)
		}
		if res.Prosa != "" {
			t.Fatalf("expected empty Prosa output on $eof guard boundary, got %q", res.Prosa)
		}
	})
}

func TestConditionalPreprocessingBeforeLexing(t *testing.T) {
	for _, fixture := range []struct {
		name         string
		src          string
		always       string
		optional     string
		alwaysLine   int
		optionalLine int
		actionBlocks bool
	}{
		{
			name: "comment delimiters",
			src: `/*
%ifdef FEATURE
*/
start ::= A.
/*
%endif
*/
start ::= B.
`,
			always: "B", optional: "A", alwaysLine: 8, optionalLine: 4,
		},
		{
			name: "action delimiters with CRLF",
			src: strings.ReplaceAll(`start ::= B. {
%ifdef FEATURE
}
start ::= A. {
%endif
}
`, "\n", "\r\n"),
			always: "B", optional: "A", alwaysLine: 1, optionalLine: 4,
			actionBlocks: true,
		},
	} {
		for _, enabled := range []bool{false, true} {
			name := fmt.Sprintf("%s/FEATURE=%t", fixture.name, enabled)
			t.Run(name, func(t *testing.T) {
				opts := ParseOptions{Filename: "raw.y"}
				wantLines := map[string]int{fixture.always: fixture.alwaysLine}
				accept := [][]string{{fixture.always}}
				var reject [][]string
				if enabled {
					opts.Defines = []string{"FEATURE"}
					wantLines[fixture.optional] = fixture.optionalLine
					accept = append(accept, []string{fixture.optional})
				} else {
					reject = [][]string{{fixture.optional}}
				}

				g, err := ParseWithOptions(fixture.src, opts)
				if err != nil {
					t.Fatal(err)
				}
				prod := g.ByName["start"]
				if prod == nil || len(prod.Alternatives) != len(wantLines) {
					t.Fatalf("start = %+v, want %d alternatives", prod, len(wantLines))
				}
				for _, alt := range prod.Alternatives {
					if len(alt.Symbols) != 1 {
						t.Fatalf("alternative = %+v, want a single symbol", alt)
					}
					sym := alt.Symbols[0]
					want := Pos{File: "raw.y", Line: wantLines[sym.Name], Col: 11}
					if sym.Pos != want || alt.HasAction != fixture.actionBlocks {
						t.Errorf("%s at %v with action=%t, want %v with action=%t", sym.Name, sym.Pos, alt.HasAction, want, fixture.actionBlocks)
					}
				}
				res, err := Convert(g, ConvertOptions{})
				if err != nil {
					t.Fatal(err)
				}
				root := res.Report.Roots[0]
				harness := buildRecognitionHarness("rawcond", root, accept, reject)
				runGeneratedGoTest(t, "rawcond", res.Prosa, root, res.Report.ExternalTokens, res.Report.ChoicePolicy, harness)
			})
		}
	}
}

func TestRawConditionalSourceLocations(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		line int
		col  int
		msg  string
	}{
		{"invalid directive inside comment", "/*\r\n%ifdef \r\n*/\r\nstart ::= A.\r\n", 2, 1, "missing macro identifier"},
		{"lexical error after inactive input", "%ifdef OFF\r\n/* \" {\r\n%endif\r\n  @\r\n", 4, 3, "unexpected character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseWithOptions(tc.src, ParseOptions{Filename: "raw.y"})
			var sourceErr *SourceError
			want := Pos{File: "raw.y", Line: tc.line, Col: tc.col}
			if !errors.As(err, &sourceErr) || sourceErr.Pos != want || !strings.Contains(sourceErr.Msg, tc.msg) {
				t.Fatalf("got %v, want %v containing %q", err, want, tc.msg)
			}
		})
	}
}

func TestIndentedConditionalTextInComments(t *testing.T) {
	const src = "/*\n %ifdef FEATURE\n*/\nstart ::= A.\n/*\n %endif\n*/\nstart ::= B.\n"
	g, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if prod := g.ByName["start"]; prod == nil || len(prod.Alternatives) != 2 {
		t.Fatalf("start = %+v, want both alternatives", prod)
	}
}

func TestConditionalDirectiveLineRemainder(t *testing.T) {
	const src = `%ifdef FEATURE
start ::= A.
%else start ::= B.
start ::= C.
%endif start ::= D.
start ::= E.
`
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"C"}, {"E"}}, [][]string{{"A"}, {"B"}, {"D"}},
	)
}

func TestEquivalentMultiterminals(t *testing.T) {
	const src = `%token_class ops A B.
start ::= ops X.
start ::= A|B Y.
`
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"A", "X"}, {"B", "X"}, {"A", "Y"}, {"B", "Y"}},
		[][]string{{"A"}, {"Y", "B"}, {"B", "X", "Y"}},
	)

	const exprSrc = `%token_class ops A B.
%left PLUS.
start ::= expr.
expr ::= expr PLUS expr.
expr ::= ops first.
expr ::= A|B second.
first ::= X.
second ::= Y.
`
	verifyGeneratedRecognition(t, exprSrc, ConvertOptions{},
		[][]string{{"A", "X"}, {"A", "Y"}, {"B", "X", "PLUS", "A", "Y"}},
		[][]string{{"Y"}, {"A", "X", "PLUS"}, {"A", "X", "PLUS", "Y"}},
	)
}

func TestEmptyEffectiveGrammar(t *testing.T) {
	const src = "start ::= A.\n"
	for _, manifest := range []*SelectManifest{
		{ExcludeRules: []string{"start"}},
		{ExcludeAlts: map[string][]int{"start": {0}}},
	} {
		res, err := parseAndConvert(src, ConvertOptions{Manifest: manifest, ReportOnly: true})
		var sourceErr *SourceError
		if !errors.As(err, &sourceErr) || sourceErr.Pos.Line != 1 || sourceErr.Pos.Col != 1 ||
			!strings.Contains(sourceErr.Msg, "no productions remain") || res.Prosa != "" {
			t.Fatalf("empty selection returned %q, %v, want an empty result and source-located error", res.Prosa, err)
		}
	}

	opts := ConvertOptions{
		Manifest: &SelectManifest{ExcludeRules: []string{"start"}},
		Augmentations: []*CategoryAugmentation{{
			RuleOrder:  []string{"replacement"},
			RuleTokens: map[string][]AugmentedToken{"replacement": {{Token: "B"}}},
		}},
	}
	verifyGeneratedRecognition(t, src, opts, [][]string{{"B"}}, [][]string{{"A"}})
}

func TestTrailingRuleMetadataOrder(t *testing.T) {
	const src = "%left T.\nstart ::= A. [T] {}\nstart ::= B. {} [T]\n"
	g, err := ParseWithOptions(src, ParseOptions{Filename: "metadata.y"})
	if err != nil {
		t.Fatal(err)
	}
	if g.StrippedActions != 2 || len(g.ByName["start"].Alternatives) != 2 {
		t.Fatalf("grammar lost rule metadata: actions=%d productions=%+v", g.StrippedActions, g.Productions)
	}
	for _, alt := range g.ByName["start"].Alternatives {
		if !alt.HasAction || alt.Prec != "T" || alt.PrecPos.Line != alt.Line {
			t.Fatalf("invalid trailing metadata: %+v", alt)
		}
	}
	res, err := Convert(g, ConvertOptions{})
	if err != nil || res.Report.StrippedActions != 2 || len(res.Report.PrecAnnotatedRules) != 2 {
		t.Fatalf("Convert returned report %+v, %v, want two actions and two precedence annotations", res.Report, err)
	}
}

func TestInlineMultiterminalsAndPureLists(t *testing.T) {
	const src = `
%left PLUS|MINUS?
`
	_ = src
	const grammar = `
%left PLUS MINUS.
%left STAR SLASH.
start ::= list.
list ::= list COMMA expr.
list ::= expr.
expr ::= expr PLUS|MINUS expr.
expr ::= expr STAR|SLASH expr.
expr ::= ATOM.
`
	res, err := parseAndConvert(grammar, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	testCode := exprTreeHarness("list", "ATOM") + `
func TestMultiterminalExprAndList(t *testing.T) {
	// Parse "a + b * c, d / e"
	node, err := parseSeq(t,
		[2]string{"ATOM", "a"}, [2]string{"PLUS", "+"}, [2]string{"ATOM", "b"}, [2]string{"STAR", "*"}, [2]string{"ATOM", "c"},
		[2]string{"COMMA", ","},
		[2]string{"ATOM", "d"}, [2]string{"SLASH", "/"}, [2]string{"ATOM", "e"},
	)
	if err != nil { t.Fatalf("parse failed: %v", err) }
	if node == nil || len(node.children) < 2 {
		t.Fatalf("expected list with 2 expressions, got %+v", node)
	}
}
`
	runGeneratedGoTest(t, "exprtest", res.Prosa, "list", res.Report.ExternalTokens, res.Report.ChoicePolicy, testCode)
}

func TestGrammarValidationEdgeCases(t *testing.T) {
	badInputs := []struct {
		name    string
		src     string
		defines []string
		wantSub string
	}{
		{"unclosed-ifdef", "%ifdef FOO\nstart ::= A.\n", nil, "unclosed conditional"},
		{"stray-else", "%else\nstart ::= A.\n", nil, "%else without matching"},
		{"duplicate-else", "%ifdef X\n%else\n%else\n%endif\n", nil, "duplicate %else"},
		{"stray-endif", "%endif\n", nil, "%endif without matching"},
		{"self-fallback", "%fallback A A.\nstart ::= A.\n", nil, "cannot fall back to itself"},
		{"cyclic-fallback", "%fallback A B.\n%fallback B A.\nstart ::= A.\n", nil, "cyclic %fallback"},
		{"undef-nonterminal", "start ::= missing_rule.\n", nil, "undefined nonterminal"},
		{"lhs-collides-token", "%token FOO.\nFOO ::= BAR.\n", nil, "collides with declared terminal"},
		{"overlapping-inline-multiterminal", "start ::= LOW|HIGH X.\nstart ::= HIGH Y.\n", nil, "shift/shift"},
		{"partially-overlapping-multiterminals", "%token_class ops A B.\nstart ::= ops X.\nstart ::= B|C Y.\n", nil, "shift/shift"},
		{"different-multiterminal-order", "%token_class ops A B.\nstart ::= ops X.\nstart ::= B|A Y.\n", nil, "shift/shift"},
		{"unresolved-rr-missing-prec", "start ::= first END.\nstart ::= second END.\nfirst ::= ITEM.\nsecond ::= ITEM.\n", nil, "reduce/reduce"},
		{"duplicate-precedence", "%left T.\nstart ::= A. [T] {} [T]\n", nil, "duplicate precedence annotation"},
		{"duplicate-action", "%left T.\nstart ::= A. {} [T] {}\n", nil, "duplicate action block"},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWithDefinesAndConvert(tc.src, ParseOptions{Filename: "bad.y", Defines: tc.defines}, ConvertOptions{})
			var se *SourceError
			if !errors.As(err, &se) || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("%s: expected SourceError containing %q, got %v", tc.name, tc.wantSub, err)
			}
		})
	}
}

func TestNullableDerivationLookahead(t *testing.T) {
	for _, tc := range []struct {
		name, grammar  string
		accept, reject [][]string
	}{
		{
			name: "precedence",
			grammar: `%%left LOW.
%%left T.
start ::= %s T A.
start ::= T B.
start ::= X %s C.
inner ::= . [LOW]
`,
			accept: [][]string{{"T", "B"}, {"X", "C"}},
			reject: [][]string{{"T", "A"}},
		},
		{
			name: "fallback",
			grammar: `%%fallback NAME KW.
start ::= OPEN %s KW A.
start ::= OPEN NAME B.
start ::= X %s C.
inner ::= .
`,
			accept: [][]string{{"OPEN", "KW", "B"}, {"OPEN", "NAME", "B"}, {"X", "C"}},
			reject: [][]string{{"OPEN", "KW", "A"}},
		},
	} {
		for _, wrapper := range []struct {
			name, child, rules string
		}{
			{name: "direct", child: "inner"},
			{name: "nested", child: "parent", rules: "parent ::= middle.\nmiddle ::= inner.\n"},
		} {
			t.Run(tc.name+"/"+wrapper.name, func(t *testing.T) {
				src := fmt.Sprintf(tc.grammar, wrapper.child, wrapper.child) + wrapper.rules
				verifyGeneratedRecognition(t, src, ConvertOptions{}, tc.accept, tc.reject)
			})
		}
	}
}

func TestGuardedNullablePrefixBeforeAnotherNullable(t *testing.T) {
	const src = `%left LOW.
%left T.
start ::= parent T A.
start ::= T B.
start ::= X parent C.
parent ::= before after.
before ::= Z.
before ::= . [LOW]
after ::= T.
after ::= . [LOW]
`
	verifyGeneratedRecognition(t, src, ConvertOptions{},
		[][]string{{"T", "B"}, {"Z", "T", "T", "A"}, {"X", "C"}, {"X", "T", "C"}},
		[][]string{{"T", "A"}, {"T", "T", "A"}, {"Z", "T", "A"}},
	)
}

func TestNullablePostfixTailChildFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, rules string }{
		{"empty", "wrapper ::= child.\nchild ::= ."},
		{"optional", "wrapper ::= ITEM.\nwrapper ::= ."},
		{"nested", "wrapper ::= child.\nchild ::= ITEM.\nchild ::= ."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `%left PLUS.
%left POST.
start ::= expr.
expr ::= expr POST wrapper T. [POST]
expr ::= expr PLUS expr. [PLUS]
expr ::= ATOM.
` + tc.rules + "\n"
			res, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "tail.y"}, ConvertOptions{})
			var sourceErr *SourceError
			want := Pos{File: "tail.y", Line: 4, Col: 20}
			if !errors.As(err, &sourceErr) || sourceErr.Pos != want ||
				!strings.Contains(sourceErr.Msg, "cannot preserve the empty branch") {
				t.Fatalf("got %v, want a source-located postfix tail error at %v", err, want)
			}
			if res.Prosa != "" || res.Report.Compilable {
				t.Fatalf("emission refused for empty postfix tail but got fragment %q, compilable=%t", res.Prosa, res.Report.Compilable)
			}
		})
	}
}

func TestEmptyGuardSummaryAcrossAlternatives(t *testing.T) {
	child := &Production{Name: "child", Alternatives: []Alternative{
		{EndGuardNot: []string{"CHILD", "SHARED"}},
	}}
	wrapper := &Production{Name: "wrapper", Alternatives: []Alternative{
		{
			Symbols: []RHSSymbol{
				{GuardNot: []string{"LOOKAHEAD"}},
				{Name: "child", GuardNot: []string{"ENTRY"}},
			},
			EndGuardNot: []string{"END"},
		},
	}}
	choice := &Production{Name: "choice", Alternatives: []Alternative{
		{Symbols: []RHSSymbol{{Name: "wrapper"}}},
		{EndGuardNot: []string{"OTHER", "SHARED"}},
	}}
	unguarded := &Production{Name: "unguarded", Alternatives: []Alternative{
		{Symbols: []RHSSymbol{{Name: "choice"}}},
		{},
	}}
	productions := []*Production{unguarded, choice, wrapper, child}
	g := &Grammar{ByName: map[string]*Production{}}
	nullable := map[string]bool{}
	for _, p := range productions {
		g.ByName[p.Name] = p
		nullable[p.Name] = true
	}
	got, err := collectEmptyGuards(g, productions, nullable)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"child":     {"CHILD", "SHARED"},
		"wrapper":   {"CHILD", "END", "ENTRY", "LOOKAHEAD", "SHARED"},
		"choice":    {"SHARED"},
		"unguarded": nil,
	}
	for name, guards := range want {
		if !slices.Equal(got[name], guards) {
			t.Errorf("empty guards for %s = %v, want %v", name, got[name], guards)
		}
	}
}

func TestContextSpecializationGuardedNullablesAndPrefixSplit(t *testing.T) {
	t.Run("acyclic-context-specialization-fallback", func(t *testing.T) {
		const src = `
%fallback NAME KW.
start ::= OPEN item A.
start ::= ALT item B.
start ::= OPEN KW C.
item ::= NAME X.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "NAME", "X", "A"},
				{"OPEN", "KW", "C"},
				{"ALT", "NAME", "X", "B"},
				{"ALT", "KW", "X", "B"},
			},
			[][]string{
				{"OPEN", "KW", "X", "A"},
			},
		)
	})

	t.Run("guarded-nullable-with-fallback", func(t *testing.T) {
		const src = `
%fallback NAME KW.
start ::= OPEN opt KW A.
start ::= OPEN NAME B.
opt ::= T.
opt ::= .
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{
				{"OPEN", "T", "KW", "A"},
				{"OPEN", "KW", "B"},
				{"OPEN", "NAME", "B"},
			},
			[][]string{
				{"OPEN", "KW", "A"},
			},
		)
	})

	t.Run("prefix-mixed-with-split-token-class", func(t *testing.T) {
		const src = `
%left LOW.
%right NEG.
%left MED.
%left HIGH.
%token_class ops LOW HIGH.
start ::= expr.
expr ::= expr ops expr.
expr ::= expr MED expr.
expr ::= NEG expr.
expr ::= ATOM.
`
		res, err := parseAndConvert(src, ConvertOptions{})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		testCode := exprTreeHarness(res.Report.Roots[0], "ATOM") + `
func TestPrefixWithSplitOps(t *testing.T) {
	// LOW(1) < NEG(2, right) < MED(3) < HIGH(4).
	n, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"HIGH", "HIGH"}, [2]string{"NEG", "NEG"}, [2]string{"ATOM", "b"}, [2]string{"MED", "MED"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n); got != "HIGH(a, NEG(MED(b, c)))" {
		t.Fatalf("got %s, want HIGH(a, NEG(MED(b, c)))", got)
	}
	n2, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"HIGH", "HIGH"}, [2]string{"NEG", "NEG"}, [2]string{"ATOM", "b"}, [2]string{"LOW", "LOW"}, [2]string{"ATOM", "c"})
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if got := showExpr(n2); got != "LOW(HIGH(a, NEG(b)), c)" {
		t.Fatalf("got %s, want LOW(HIGH(a, NEG(b)), c)", got)
	}
}
`
		runGeneratedGoTest(t, "exprtest", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, testCode)

		// Also verify when %right NEG is BELOW LOW (%token_class ops LOW HIGH),
		// lowering NEG via Atom + expr__after(NEG) still admits LOW inside NEG!
		const lowNegSrc = `
%right NEG.
%left LOW.
%left MED.
%left HIGH.
%token_class ops LOW HIGH.
start ::= expr.
expr ::= expr ops expr.
expr ::= expr MED expr.
expr ::= NEG expr.
expr ::= ATOM.
`
		resLowNeg, err := parseAndConvert(lowNegSrc, ConvertOptions{})
		if err != nil {
			t.Fatalf("Convert lowNegSrc failed: %v", err)
		}
		verifyGeneratedRecognition(t, lowNegSrc, ConvertOptions{},
			[][]string{
				{"ATOM", "HIGH", "NEG", "ATOM", "LOW", "ATOM"},
				{"NEG", "ATOM", "MED", "ATOM"},
			},
			nil,
		)
		_ = resLowNeg
	})

	t.Run("ifndef-branch-selection", func(t *testing.T) {
		const src = `
%ifndef DISABLE_X
start ::= X.
%else
start ::= Y.
%endif
`
		verifyGeneratedRecognition(t, src, ConvertOptions{}, [][]string{{"X"}}, [][]string{{"Y"}})
		g, err := ParseWithOptions(src, ParseOptions{Filename: "ifn.y", Defines: []string{"DISABLE_X"}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := Convert(g, ConvertOptions{})
		if err != nil {
			t.Fatal(err)
		}
		runGeneratedGoTest(t, "ifndef", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, `package ifndef
import (
	"fmt"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type node struct{ env tree.Envelope }
func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(int) (tree.Node, bool) { return nil, false }
type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func TestDisabled(t *testing.T) {
	rules := map[string]p.Rule{"entry": Prosa`+res.Report.Roots[0]+`()}
	if err := ProsaRegisterRules(rules); err != nil { t.Fatal(err) }
	builders := p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) { return &node{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("%v", prob) },
	}
	eng, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	if _, _, err := eng.Start(&src{[]p.Token{{Kind: "Y", Text: "Y", Span: tree.Span{Source: "test", Start: 0, End: 1}}}}, "").Run(); err != nil {
		t.Fatalf("expected Y accepted with -D DISABLE_X: %v", err)
	}
}
`)
	})

	t.Run("indirect-left-recursion-report-only-and-empty-root", func(t *testing.T) {
		const ind = "a ::= b X.\nb ::= a Y | Z.\n"
		g, err := Parse(ind)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Convert(g, ConvertOptions{ReportOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Compilable || len(res.Report.IndirectLeftRecursive) == 0 {
			t.Fatalf("expected indirect left-recursion reported cleanly, got %+v", res.Report)
		}
		if _, err := Convert(g, ConvertOptions{}); err == nil {
			t.Fatal("expected error without -report-only on indirect left recursion")
		}

		const emp = "empty_root ::= .\n"
		ge, err := Parse(emp)
		if err != nil {
			t.Fatal(err)
		}
		re, err := Convert(ge, ConvertOptions{ReportOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if re.Report.Compilable || len(re.Report.EmptyRoots) != 1 || re.Report.EmptyRoots[0] != "empty_root" {
			t.Fatalf("expected empty_root reported, got %+v", re.Report)
		}
	})
}

func verifyMultiRootRecognition(
	t *testing.T,
	lemonSrc string,
	roots []string,
	cases map[string]struct {
		accept [][]string
		reject [][]string
	},
) {
	t.Helper()
	res, err := parseAndConvert(lemonSrc, ConvertOptions{Roots: roots})
	if err != nil {
		t.Fatalf("Convert(roots=%v) failed: %v\nsrc:\n%s", roots, err, lemonSrc)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable result for roots=%v, got %+v", roots, res.Report)
	}

	for _, root := range roots {
		spec, ok := cases[root]
		if !ok {
			t.Fatalf("missing test spec for root %q", root)
		}
		prosaRoot := root
		if san := res.Report.SanitizedNames[root]; san != "" {
			prosaRoot = san
		}
		harness := buildRecognitionHarness("multiroot", prosaRoot, spec.accept, spec.reject)
		runGeneratedGoTest(t, "multiroot", res.Prosa, prosaRoot, res.Report.ExternalTokens, res.Report.ChoicePolicy, harness)
	}
}

func TestLemonDefaultReductionTieWithFallback(t *testing.T) {
	t.Run("fallback-target-declared-before-source", func(t *testing.T) {
		const src = `
%token B A ITEM X Y.
%fallback B A.
start ::= one A X.
start ::= two B Y.
one ::= ITEM.
two ::= ITEM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{{"ITEM", "A", "X"}, {"ITEM", "B", "Y"}},
			[][]string{{"ITEM", "A", "Y"}, {"ITEM", "B", "X"}},
		)
	})

	t.Run("fallback-source-declared-before-target-changes-default", func(t *testing.T) {
		const src = `
%token A B ITEM X Y.
%fallback B A.
start ::= one A X.
start ::= two B Y.
one ::= ITEM.
two ::= ITEM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{{"ITEM", "A", "Y"}, {"ITEM", "B", "Y"}},
			[][]string{{"ITEM", "A", "X"}, {"ITEM", "B", "X"}},
		)
	})

	t.Run("higher-frequency-reduction-beats-earlier-declared-token", func(t *testing.T) {
		const src = `
%token A B1 B2 ITEM X Y.
%fallback B1 A.
start ::= one A X.
start ::= two B1 Y.
start ::= two B2 Y.
one ::= ITEM.
two ::= ITEM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{{"ITEM", "A", "X"}, {"ITEM", "B1", "Y"}, {"ITEM", "B2", "Y"}},
			[][]string{{"ITEM", "A", "Y"}, {"ITEM", "B1", "X"}},
		)
	})

	t.Run("eof-beats-terminal-in-default-reduction-tie", func(t *testing.T) {
		const src = `
%token B A ITEM.
%fallback B A.
start ::= one.
start ::= two B.
one ::= ITEM.
two ::= ITEM.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{},
			[][]string{{"ITEM"}, {"ITEM", "B"}, {"ITEM", "A"}},
			[][]string{{"A"}, {"ITEM", "A", "B"}},
		)
	})
}

func TestLemonMultiRootIsolation(t *testing.T) {
	t.Run("multi-root-shared-acyclic-fallback-override-both-orders", func(t *testing.T) {
		const src = `
%fallback ID KW.
start ::= KW A.
start ::= name B.
name ::= ID.
`
		verifyGeneratedRecognition(t, src, ConvertOptions{Roots: []string{"start"}},
			[][]string{{"KW", "A"}, {"ID", "B"}},
			[][]string{{"KW", "B"}, {"ID", "A"}},
		)
		verifyGeneratedRecognition(t, src, ConvertOptions{Roots: []string{"name"}},
			[][]string{{"ID"}, {"KW"}},
			[][]string{{"A"}, {"B"}},
		)
		cases := map[string]struct {
			accept [][]string
			reject [][]string
		}{
			"start": {
				accept: [][]string{{"KW", "A"}, {"ID", "B"}},
				reject: [][]string{{"KW", "B"}, {"ID", "A"}},
			},
			"name": {
				accept: [][]string{{"ID"}, {"KW"}},
				reject: [][]string{{"A"}, {"B"}},
			},
		}
		verifyMultiRootRecognition(t, src, []string{"start", "name"}, cases)
		verifyMultiRootRecognition(t, src, []string{"name", "start"}, cases)
	})

	t.Run("multi-root-expr-sharing-fallback-child-both-orders", func(t *testing.T) {
		const src = `
%right KW.
%left PLUS.
%fallback ID KW.
expr ::= expr PLUS expr.
expr ::= KW COLON expr.
expr ::= name.
name ::= ID.
`
		cases := map[string]struct {
			accept [][]string
			reject [][]string
		}{
			"expr": {
				accept: [][]string{
					{"ID"},
					{"ID", "PLUS", "ID"},
					{"KW", "COLON", "ID"},
					{"KW", "COLON", "ID", "PLUS", "ID"},
					{"KW", "COLON", "KW", "COLON", "ID"},
				},
				reject: [][]string{
					{"KW"},
					{"KW", "PLUS", "ID"},
				},
			},
			"name": {
				accept: [][]string{{"ID"}, {"KW"}},
				reject: [][]string{{"PLUS"}, {"COLON"}},
			},
		}
		verifyMultiRootRecognition(t, src, []string{"expr", "name"}, cases)
		verifyMultiRootRecognition(t, src, []string{"name", "expr"}, cases)
	})

	t.Run("list-with-first-fallback-and-list-child-fallback", func(t *testing.T) {
		const firstFallbackSrc = `
%fallback ID KW.
start ::= KW A.
start ::= list B.
list ::= list item.
list ::= item.
item ::= ID.
`
		verifyGeneratedRecognition(t, firstFallbackSrc, ConvertOptions{},
			[][]string{{"KW", "A"}, {"ID", "B"}, {"ID", "ID", "B"}, {"ID", "KW", "B"}},
			[][]string{{"KW", "B"}},
		)

		const childFallbackSrc = `
%fallback FOO KW.
start ::= list END.
list ::= list SEMI entry.
list ::= entry.
entry ::= TAG FOO.
`
		verifyGeneratedRecognition(t, childFallbackSrc, ConvertOptions{},
			[][]string{{"TAG", "FOO", "END"}, {"TAG", "KW", "SEMI", "TAG", "FOO", "END"}},
			[][]string{{"TAG", "END"}, {"FOO", "END"}},
		)
	})

	t.Run("fail-closed-multi-root-divergent-cyclic-rule", func(t *testing.T) {
		const src = `
%fallback ID KW.
a ::= KW A.
a ::= seq B.
b ::= seq B.
seq ::= TAG seq.
seq ::= ID.
`
		_, err := parseWithDefinesAndConvert(src, ParseOptions{Filename: "cyc.y"}, ConvertOptions{Roots: []string{"a", "b"}})
		var se *SourceError
		if !errors.As(err, &se) {
			t.Fatalf("expected SourceError for multi-root divergent cyclic rule, got %v", err)
		}
	})
}

func TestLemonAllocatorAndTokenClassSyntax(t *testing.T) {
	const src = `%realloc grow_stack
%free {release_stack}
%left THIRD.
%right SECOND.
%token_class op SECOND | THIRD FIRST.
start ::= expr.
expr ::= expr op expr.
expr ::= ATOM.
`
	g, err := ParseWithOptions(src, ParseOptions{Filename: "metadata.y"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []DirectiveRef{
		{Name: "%realloc", Symbol: "grow_stack", Line: 1, Col: 1},
		{Name: "%free", Symbol: "release_stack", Line: 2, Col: 1},
	}; !slices.Equal(g.Directives, want) {
		t.Fatalf("directives = %+v, want %+v", g.Directives, want)
	}
	if want := []string{"SECOND", "THIRD", "FIRST"}; !slices.Equal(g.TokenClasses[0].Members, want) {
		t.Fatalf("class members = %v, want %v", g.TokenClasses[0].Members, want)
	}
	_, _, prec, _ := lemonRulePrec(g, buildPrecLookup(g), g.ByName["expr"].Alternatives[0])
	if prec != "SECOND" {
		t.Fatalf("rule precedence = %q, want SECOND", prec)
	}
	for _, tc := range []struct{ input, want string }{
		{"%realloc {}", ":1:10: %realloc braced argument must be a valid identifier"},
		{"%free 12", ":1:1: %free expects a bare, braced, or quoted identifier"},
		{`%free "two words"`, ":1:7: %free quoted argument must be a valid identifier"},
		{`%free "open`, ":1:7: unterminated quoted Lemon declaration argument"},
		{"%free release.", ":1:14: unexpected '.' after %free release"},
		{"%token_class group | FIRST.", ":1:20: expected terminal or '.'"},
		{"%token_class group FIRST || SECOND.", ":1:27: expected terminal after '|'"},
		{"%token_class group FIRST | .", ":1:28: expected terminal after '|'"},
		{"%unknown release", ":1:1: unsupported Lemon directive %unknown"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := ParseWithOptions(tc.input+"\nstart ::= ATOM.\n", ParseOptions{Filename: "metadata.y"})
			if err == nil || !strings.Contains(err.Error(), "metadata.y"+tc.want) {
				t.Fatalf("got %v, want metadata.y%s", err, tc.want)
			}
		})
	}
}

func TestLemonDelimitedListRecursion(t *testing.T) {
	const rules = `start ::= BEGIN items CLOSE.
items ::= items OPEN items CLOSE.
`
	t.Run("consuming-base", func(t *testing.T) {
		verifyGeneratedRecognition(t, rules+"items ::= ITEM.\n", ConvertOptions{},
			[][]string{
				{"BEGIN", "ITEM", "CLOSE"},
				{"BEGIN", "ITEM", "OPEN", "ITEM", "OPEN", "ITEM", "CLOSE", "CLOSE", "CLOSE"},
			},
			[][]string{
				{"BEGIN", "CLOSE"},
				{"BEGIN", "ITEM", "OPEN", "CLOSE", "CLOSE"},
				{"BEGIN", "ITEM", "OPEN", "ITEM", "CLOSE"},
				{"BEGIN", "ITEM", "CLOSE", "CLOSE"},
			})
	})
	t.Run("nullable-base", func(t *testing.T) {
		verifyGeneratedRecognition(t, rules+"items ::= .\nitems ::= items ITEM|OTHER.\n", ConvertOptions{},
			[][]string{
				{"BEGIN", "CLOSE"},
				{"BEGIN", "OPEN", "CLOSE", "CLOSE"},
				{"BEGIN", "OPEN", "OPEN", "CLOSE", "CLOSE", "OPEN", "OTHER", "CLOSE", "CLOSE"},
				{"BEGIN", "ITEM", "OPEN", "OTHER", "CLOSE", "ITEM", "CLOSE"},
			},
			[][]string{
				{"BEGIN"},
				{"BEGIN", "OPEN", "CLOSE"},
				{"BEGIN", "OPEN", "CLOSE", "CLOSE", "CLOSE"},
				{"BEGIN", "OPEN", "OPEN", "CLOSE", "CLOSE"},
			})
	})
	t.Run("nested-tree", func(t *testing.T) {
		res, err := parseAndConvert(rules+"items ::= .\nitems ::= items ITEM.\n", ConvertOptions{ChoicePolicy: "first"})
		if err != nil {
			t.Fatal(err)
		}
		root := res.Report.Roots[0]
		harness := exprTreeHarness(root, "ITEM") + `
func TestNestedChildren(t *testing.T) {
	var input [][2]string
	for _, kind := range strings.Fields("BEGIN OPEN OPEN CLOSE CLOSE OPEN ITEM CLOSE CLOSE") {
		input = append(input, [2]string{kind, kind})
	}
	n, err := parseSeq(t, input...)
	if err != nil { t.Fatal(err) }
	if len(n.children) != 1 { t.Fatalf("expected one outer list, got %d children", len(n.children)) }
	outer := n.children[0]
	if len(outer.children) != 2 { t.Fatalf("expected two nonempty inner lists, got %d", len(outer.children)) }
	for i, want := range []string{"OPEN CLOSE", "ITEM"} {
		child := outer.children[i]
		var kinds []string
		for _, tok := range child.tokens { kinds = append(kinds, string(tok.Kind)) }
		if got := strings.Join(kinds, " "); got != want || len(child.children) != 0 {
			t.Fatalf("child %d: tokens %q, %d children; want %q and no children", i, got, len(child.children), want)
		}
	}
}
`
		runGeneratedGoTest(t, "exprtest", res.Prosa, root, res.Report.ExternalTokens, res.Report.ChoicePolicy, harness)
	})
	t.Run("overlapping-caller", func(t *testing.T) {
		const src = `start ::= BEGIN items OPEN ITEM CLOSE.
items ::= items OPEN items CLOSE.
items ::= ITEM.
`
		_, err := parseAndConvert(src, ConvertOptions{})
		if err == nil || !strings.Contains(err.Error(), "test.y:1:17: delimited list items requires caller start to continue with closing token CLOSE") {
			t.Fatalf("expected a source diagnostic for tail ownership, got %v", err)
		}
	})
}

func TestLemonNonterminalInfixOperators(t *testing.T) {
	t.Run("singleton-explicit-override", func(t *testing.T) {
		const src = `%left LINK.
%left MID.
%left TIGHT.
%right NEG.
start ::= expr.
expr ::= expr op expr. [TIGHT]
expr ::= expr MID expr.
expr ::= NEG expr.
expr ::= ATOM.
op ::= LINK.
`
		res, err := parseAndConvert(src, ConvertOptions{})
		if err != nil {
			t.Fatal(err)
		}
		harness := exprTreeHarness(res.Report.Roots[0], "ATOM") + `
func TestGrouping(t *testing.T) {
	n, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{"LINK", "LINK"},
		[2]string{"NEG", "NEG"}, [2]string{"ATOM", "b"})
	if err != nil { t.Fatal(err) }
	if got := showExpr(n); got != "LINK(a, NEG(b))" { t.Fatalf("unexpected grouping %s", got) }
	for _, tc := range []struct {
		operators [2]string
		want string
	}{
		{[2]string{"LINK", "MID"}, "MID(LINK(a, b), c)"},
		{[2]string{"MID", "LINK"}, "LINK(MID(a, b), c)"},
	} {
		n, err := parseSeq(t, [2]string{"ATOM", "a"}, [2]string{tc.operators[0], tc.operators[0]},
			[2]string{"ATOM", "b"}, [2]string{tc.operators[1], tc.operators[1]}, [2]string{"ATOM", "c"})
		if err != nil { t.Fatal(err) }
		if got := showExpr(n); got != tc.want { t.Fatalf("got %s, want %s", got, tc.want) }
	}
}
`
		runGeneratedGoTest(t, "exprtest", res.Prosa, res.Report.Roots[0], res.Report.ExternalTokens, res.Report.ChoicePolicy, harness)
	})

	t.Run("shared-prefix-with-suffix-and-fallback", func(t *testing.T) {
		const src = `%left LOW.
%left JOIN JOIN2.
%right HIGH.
%left SUFFIX.
%fallback ATOM JOIN.
%token_class lead JOIN|JOIN2.
start ::= expr.
expr ::= expr LOW expr.
expr ::= expr op expr. [JOIN]
expr ::= expr op expr SUFFIX expr. [JOIN]
expr ::= expr HIGH expr.
expr ::= ATOM.
op ::= lead.
op ::= lead DETAIL.
`
		const grouping = `
func showAliasExpr(n *astNode) string {
	if len(n.fieldTok["operator"]) != 0 && len(n.fields["left"]) == 1 {
		op := n.fieldTok["operator"][0].Text
		left := showAliasExpr(n.fields["left"][0])
		if rhs := n.fields["right"]; len(rhs) == 1 {
			return fmt.Sprintf("%s(%s, %s)", op, left, showAliasExpr(rhs[0]))
		}
		if operands := n.fields["suffix"]; len(operands) != 0 {
			parts := []string{left}
			for _, tok := range n.fieldTok["suffix"] {
				if tok.Kind == "DETAIL" && tok.Span.Start < operands[0].tokens[0].Span.Start {
					op += "+DETAIL"
				}
				if tok.Kind == "SUFFIX" && len(operands) == 2 &&
					tok.Span.Start >= operands[0].tokens[len(operands[0].tokens)-1].Span.End &&
					tok.Span.End <= operands[1].tokens[0].Span.Start {
					op += "+SUFFIX"
				}
			}
			for _, operand := range operands { parts = append(parts, showAliasExpr(operand)) }
			return fmt.Sprintf("%s(%s)", op, strings.Join(parts, ", "))
		}
	}
	if len(n.children) == 1 { return showAliasExpr(n.children[0]) }
	return showExpr(n)
}
func TestGrouping(t *testing.T) {
	for _, tc := range []struct { input, want string }{
		{"a JOIN b", "JOIN(a, b)"},
		{"a JOIN DETAIL b", "JOIN+DETAIL(a, b)"},
		{"a JOIN2 DETAIL b", "JOIN2+DETAIL(a, b)"},
		{"a JOIN b JOIN c", "JOIN(JOIN(a, b), c)"},
		{"a LOW b JOIN c HIGH d", "LOW(a, JOIN(b, HIGH(c, d)))"},
		{"a HIGH b JOIN c LOW d", "LOW(JOIN(HIGH(a, b), c), d)"},
		{"a JOIN b SUFFIX c", "JOIN+SUFFIX(a, b, c)"},
		{"a JOIN DETAIL b HIGH c SUFFIX d HIGH e LOW f", "LOW(JOIN+DETAIL+SUFFIX(a, HIGH(b, c), HIGH(d, e)), f)"},
		{"a JOIN DETAIL b SUFFIX c JOIN d", "JOIN(JOIN+DETAIL+SUFFIX(a, b, c), d)"},
		{"JOIN JOIN JOIN", "JOIN(JOIN, JOIN)"},
		{"a HIGH b HIGH c JOIN d", "JOIN(HIGH(a, HIGH(b, c)), d)"},
		{"a JOIN DETAIL", ""},
		{"a JOIN DETAIL b SUFFIX", ""},
		{"a JOIN b SUFFIX c SUFFIX d", ""},
	} {
		var tokens [][2]string
		for _, s := range strings.Fields(tc.input) {
			kind := s
			if len(s) == 1 { kind = "ATOM" }
			tokens = append(tokens, [2]string{kind, s})
		}
		n, err := parseSeq(t, tokens...)
		if tc.want == "" {
			if err == nil { t.Errorf("%s accepted an incomplete or unexpected tail", tc.input) }
			continue
		}
		if err != nil { t.Errorf("%s: %v", tc.input, err); continue }
		if got := showAliasExpr(n); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.input, got, tc.want)
		}
	}
}
`
		for _, policy := range []string{"first", "longest"} {
			t.Run(policy, func(t *testing.T) {
				res, err := parseAndConvert(src, ConvertOptions{ChoicePolicy: policy})
				if err != nil {
					t.Fatal(err)
				}
				root := res.Report.Roots[0]
				runGeneratedGoTest(t, "exprtest", res.Prosa, root, res.Report.ExternalTokens, policy,
					exprTreeHarness(root, "ATOM")+grouping)
			})
		}
	})

	t.Run("overlapping-operator-caller", func(t *testing.T) {
		const src = `%left JOIN.
start ::= wrapper JOIN STOP.
wrapper ::= expr. [JOIN]
expr ::= expr op expr. [JOIN]
expr ::= ATOM.
op ::= JOIN.
`
		_, err := parseAndConvert(src, ConvertOptions{})
		if err == nil || !strings.Contains(err.Error(), "test.y:2:1: caller start of expr expr overlaps nonterminal infix operator lead JOIN") {
			t.Fatalf("expected a source diagnostic for caller overlap, got %v", err)
		}
	})

	t.Run("unsupported-shape", func(t *testing.T) {
		const src = `%left JOIN.
start ::= expr.
expr ::= expr op expr. [JOIN]
expr ::= ATOM.
op ::= JOIN DETAIL EXTRA.
`
		_, err := parseAndConvert(src, ConvertOptions{})
		if err == nil || !strings.Contains(err.Error(), "test.y:5:1: nonterminal infix operator op requires one- or two-terminal helper alternatives") {
			t.Fatalf("expected a source diagnostic for the unsupported helper, got %v", err)
		}
	})
}

func TestLemonItemPrecedence(t *testing.T) {
	const prec = "%left EQ.\n"
	const list = `input ::= items.
items ::= items COMMA NAME EQ VALUE.
items ::= NAME EQ VALUE.
`
	const factored = `input ::= items.
items ::= items COMMA pair.
items ::= pair.
pair ::= NAME EQ VALUE.
`
	opts := ConvertOptions{Roots: []string{"input"}}
	accept := [][]string{{"NAME", "EQ", "VALUE"}, {"NAME", "EQ", "VALUE", "COMMA", "NAME", "EQ", "VALUE"}}
	reject := [][]string{{}, {"NAME", "EQ"}, {"NAME", "EQ", "VALUE", "COMMA"}, {"NAME", "EQ", "VALUE", "COMMA", "NAME", "EQ"}}
	for _, tc := range []struct{ name, src string }{
		{"inline", prec + list}, {"no-prec", list}, {"factored", prec + factored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifyGeneratedRecognition(t, tc.src, opts, accept, reject)
		})
	}
	t.Run("deterministic", func(t *testing.T) {
		convert := func() (string, []byte) {
			res, err := parseAndConvert(prec+list, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Report.LoweredPrecRules) != 0 {
				t.Fatal("unexpected expression lowering")
			}
			b, err := GenerateTokenBindings(res.Report.ExternalTokens, res.Report.ChoicePolicy)
			if err != nil {
				t.Fatal(err)
			}
			return res.Prosa, b
		}
		a, b := convert()
		c, d := convert()
		if a != c || !bytes.Equal(b, d) {
			t.Fatal("fragment or bindings changed across conversions")
		}
	})
	t.Run("mixed", func(t *testing.T) {
		verifyGeneratedRecognition(t, prec+list+`items ::= items COMMA LP names RP EQ VALUE.
items ::= LP names RP EQ VALUE.
names ::= names COMMA NAME.
names ::= NAME.
`, opts, [][]string{{"NAME", "EQ", "VALUE", "COMMA", "LP", "NAME", "COMMA", "NAME", "RP", "EQ", "VALUE"}, {"LP", "NAME", "RP", "EQ", "VALUE", "COMMA", "NAME", "EQ", "VALUE"}},
			[][]string{{"LP", "RP", "EQ", "VALUE"}, {"LP", "NAME", "COMMA", "RP", "EQ", "VALUE"}})
	})
	t.Run("unmatched-tail", func(t *testing.T) {
		_, err := parseAndConvert(prec+strings.Replace(list, "COMMA NAME", "COMMA OTHER", 1), opts)
		if err == nil || !strings.Contains(err.Error(), "postfix operator COMMA") {
			t.Fatalf("expected postfix diagnostic, got %v", err)
		}
	})
	for _, tc := range []struct{ name, caller string }{
		{"caller-overlap", "input ::= items COMMA NAME EQ VALUE."},
		{"inherited-overlap", "input ::= wrapper COMMA NAME EQ VALUE.\nwrapper ::= items."},
		{"class-overlap", "%token_class boundary COMMA BAR.\ninput ::= items boundary NAME EQ VALUE."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseAndConvert(prec+strings.Replace(list, "input ::= items.", tc.caller, 1), opts)
			if err == nil || !strings.Contains(err.Error(), "can consume separator COMMA") {
				t.Fatalf("expected boundary diagnostic, got %v", err)
			}
		})
	}
	t.Run("operator-head", func(t *testing.T) {
		res, err := parseAndConvert("%left COMMA.\n"+prec+list, opts)
		if err != nil || len(res.Report.LoweredPrecRules) != 1 {
			t.Fatalf("expected postfix expression, got %+v, %v", res.Report.LoweredPrecRules, err)
		}
	})
}

func TestMandatoryInfixSuffix(t *testing.T) {
	const src = `%left AND.
%right NOT.
%left BETWEEN.
input ::= expr.
expr ::= ID.
expr ::= expr AND expr.
op ::= BETWEEN.
op ::= NOT BETWEEN.
expr ::= expr op expr AND expr. [BETWEEN]
`
	const grouping = `
func render(n *astNode) string {
	if len(n.fieldTok["operator"]) == 0 {
		if len(n.children) == 1 {
			return render(n.children[0])
		}
		return showExpr(n)
	}
	op := n.fieldTok["operator"][0].Text
	left := render(n.fields["left"][0])
	if rhs := n.fields["right"]; len(rhs) == 1 {
		return fmt.Sprintf("%s(%s,%s)", op, left, render(rhs[0]))
	}
	bounds := n.fields["suffix"]
	if len(bounds) == 1 {
		return fmt.Sprintf("%s(%s,%s)", op, left, render(bounds[0]))
	}
	if len(bounds) != 2 {
		return "bad bounds"
	}
	if op == "NOT" && len(n.fieldTok["suffix"]) > 0 && n.fieldTok["suffix"][0].Kind == "BETWEEN" {
		op = "NOT_BETWEEN"
	}
	return fmt.Sprintf("%s(%s,%s,%s)", op, left, render(bounds[0]), render(bounds[1]))
}
func TestGrouping(t *testing.T) {
	type example struct{ input, want string }
	cases := []example{
		{"a AND b", "AND(a,b)"},
		{"a AND b AND c", "AND(AND(a,b),c)"},
		{"a BETWEEN b AND c AND d", "AND(BETWEEN(a,b,c),d)"},
		{"a NOT BETWEEN b AND c", "NOT_BETWEEN(a,b,c)"},
		{"a AND b NOT BETWEEN c AND d", "AND(a,NOT_BETWEEN(b,c,d))"},
		{"a BETWEEN b BETWEEN c AND d AND e", "BETWEEN(a,BETWEEN(b,c,d),e)"},
		{"a BETWEEN b NOT BETWEEN c AND d AND e", "BETWEEN(a,NOT_BETWEEN(b,c,d),e)"},
		{"a BETWEEN b AND c NOT BETWEEN d AND e", "NOT_BETWEEN(BETWEEN(a,b,c),d,e)"},
		{"a BETWEEN", ""}, {"a BETWEEN b", ""}, {"a BETWEEN AND c", ""}, {"a BETWEEN b AND", ""},
		{"a BETWEEN b c", ""}, {"a NOT", ""}, {"a NOT b AND c", ""}, {"a NOT BETWEEN b AND", ""},
	}
	if withMid {
		cases = append(cases, example{"a MID b NOT BETWEEN c AND d MID e", "MID(NOT_BETWEEN(MID(a,b),c,d),e)"},
			example{"a MID b MID c", ""}, example{"a MID b BETWEEN c AND d MID e", ""})
	}
	for _, tc := range cases {
		var tokens [][2]string
		for _, s := range strings.Fields(tc.input) {
			kind := s
			if len(s) == 1 {
				kind = "ID"
			}
			tokens = append(tokens, [2]string{kind, s})
		}
		n, err := parseSeq(t, tokens...)
		if tc.want == "" {
			if err == nil {
				t.Errorf("accepted %s", tc.input)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.input, err)
			continue
		}
		if got := render(n); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.input, got, tc.want)
		}
	}
}
`
	for _, policy := range []string{"first", "longest"} {
		t.Run(policy, func(t *testing.T) {
			convert := func() (ConvertResult, []byte) {
				res, err := parseAndConvert(src, ConvertOptions{ChoicePolicy: policy})
				if err != nil {
					t.Fatal(err)
				}
				bindings, err := GenerateTokenBindings(res.Report.ExternalTokens, policy)
				if err != nil {
					t.Fatal(err)
				}
				return res, bindings
			}
			a, b := convert()
			c, d := convert()
			if a.Prosa != c.Prosa || !bytes.Equal(b, d) {
				t.Fatal("nondeterministic fragment or bindings")
			}
			root := a.Report.Roots[0]
			runGeneratedGoTest(t, "exprtest", a.Prosa, root, a.Report.ExternalTokens, policy, exprTreeHarness(root, "ID")+grouping+"\nconst withMid = false\n")

			t.Run("nonassoc-across-helper", func(t *testing.T) {
				grammar := strings.Replace(src, "%left BETWEEN.", "%nonassoc MID.\n%left BETWEEN.\n%left HIGH.", 1) + "expr ::= expr MID expr.\nexpr ::= expr HIGH expr.\n"
				res, err := parseAndConvert(grammar, ConvertOptions{ChoicePolicy: policy})
				if err != nil {
					t.Fatal(err)
				}
				runGeneratedGoTest(t, "exprtest", res.Prosa, root, res.Report.ExternalTokens, policy, exprTreeHarness(root, "ID")+grouping+"\nconst withMid = true\n")
			})
		})
	}
	t.Run("adjacent-tiers", func(t *testing.T) {
		grammar := "%left LOW.\n" + src + "%left HIGH.\nexpr ::= expr LOW expr.\nexpr ::= expr HIGH expr.\n"
		verifyGeneratedRecognition(t, grammar, ConvertOptions{},
			[][]string{{"ID", "LOW", "ID", "BETWEEN", "ID", "HIGH", "ID", "AND", "ID", "HIGH", "ID"}},
			[][]string{{"ID", "BETWEEN", "ID", "LOW", "ID", "AND", "ID"}})
	})
	t.Run("dedicated", func(t *testing.T) {
		simple := strings.Replace(src, "expr ::= expr AND expr.\n", "", 1)
		simple = strings.Replace(simple, "op ::= NOT BETWEEN.\n", "", 1)
		verifyGeneratedRecognition(t, simple, ConvertOptions{}, [][]string{{"ID", "BETWEEN", "ID", "AND", "ID"}}, [][]string{{"ID", "BETWEEN", "ID"}, {"ID", "AND", "ID"}})
	})
	for _, tc := range []struct{ name, grammar, diagnostic string }{
		{"right", strings.Replace(src, "%left AND", "%right AND", 1), "lower-precedence"},
		{"higher", strings.Replace(src, "%left AND.\n", "", 1) + "%left AND.\n", "lower-precedence"},
		{"fallback", "%fallback ID AND.\n" + src, "cannot participate"},
		{"caller", strings.Replace(src, "input ::= expr.", "input ::= expr AND END.", 1), "outside its operator suffix"},
		{"weak-helper", "%left WEAK.\n" + src + "op ::= WEAK.\n", "must bind above"},
		{"weak-postfix", "%left WEAK.\n" + src + "expr ::= expr WEAK.\n", "conflicts with shared"},
		{"peer", strings.Replace(src, "%left AND.", "%left AND PEER.", 1) + "expr ::= expr PEER expr.\n", "conflicts with shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseAndConvert(tc.grammar, ConvertOptions{})
			if err == nil || !strings.HasPrefix(err.Error(), "test.y:") || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("expected source error for %s, got %v", tc.diagnostic, err)
			}
		})
	}
}

func TestAliasCallerFallback(t *testing.T) {
	const src = `%fallback ID JOIN.
%left JOIN.
input ::= expr alias.
alias ::= ID.
alias ::= .
expr ::= ID.
expr ::= expr op expr. [JOIN]
op ::= JOIN.
`
	const checks = `
func TestRoles(t *testing.T) {
	for _, tc := range []struct{ input, expr, alias string }{
		{"ID", "ID", ""}, {"JOIN", "JOIN", ""}, {"ID ID", "ID", "ID"},
		{"ID JOIN ID", "JOIN(ID, ID)", ""},
		{"ID JOIN JOIN", "JOIN(ID, JOIN)", ""},
		{"ID JOIN ID ID", "JOIN(ID, ID)", "ID"},
		{"ID JOIN ID JOIN ID", "JOIN(JOIN(ID, ID), ID)", ""},
		{"ID JOIN", "", ""}, {"ID JOIN ID JOIN", "", ""}, {"ID ID ID", "", ""},
	} {
		var toks [][2]string
		for _, k := range strings.Fields(tc.input) {
			toks = append(toks, [2]string{k, k})
		}
		n, err := parseSeq(t, toks...)
		if tc.expr == "" {
			if err == nil {
				t.Errorf("accepted %s", tc.input)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.input, err)
			continue
		}
		if len(n.fieldTok[""]) != len(toks) || len(n.children) == 0 {
			t.Fatalf("%s: incomplete root %+v", tc.input, n)
		}
		got := showExpr(n.children[0])
		var alias string
		if len(n.children) == 2 {
			alias = showExpr(n.children[1])
		}
		if got != tc.expr || alias != tc.alias || len(n.children) > 2 {
			t.Errorf("%s: got expr %q alias %q, want %q %q", tc.input, got, alias, tc.expr, tc.alias)
		}
	}
}
`
	nullable := strings.Replace(src, "expr alias.", "expr marker alias.", 1) + "marker ::= .\n"
	chained := strings.Replace(src, "%fallback ID JOIN.", "%fallback ID SECOND.\n%fallback SECOND JOIN.", 1)
	chained = strings.Replace(chained, "%left JOIN.", "%left JOIN SECOND.", 1) + "op ::= SECOND.\n"
	for _, tc := range []struct{ name, grammar string }{
		{"direct", src}, {"nullable", nullable}, {"chained", chained},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				convert := func() (ConvertResult, []byte) {
					res, err := parseAndConvert(tc.grammar, ConvertOptions{ChoicePolicy: policy})
					if err != nil {
						t.Fatal(err)
					}
					b, err := GenerateTokenBindings(res.Report.ExternalTokens, policy)
					if err != nil {
						t.Fatal(err)
					}
					return res, b
				}
				a, b := convert()
				c, d := convert()
				if a.Prosa != c.Prosa || !bytes.Equal(b, d) {
					t.Fatal("unstable fragment or bindings")
				}
				root := a.Report.Roots[0]
				runGeneratedGoTest(t, "exprtest", a.Prosa, root, a.Report.ExternalTokens, policy, exprTreeHarness(root, "ID")+checks)
			})
		}
	}
	for _, control := range []string{strings.TrimPrefix(src, "%fallback ID JOIN.\n"), strings.Replace(src, "alias ::= ID.", "alias ::= AS ID.", 1)} {
		if _, err := parseAndConvert(control, ConvertOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("caller-shifts-before-atom-reduces", func(t *testing.T) {
		// Lemon shifts JOIN into the caller and requires END. Treating
		// the first ID as an expression would also accept ID JOIN ID.
		const grammar = `%fallback ID JOIN.
%left ATOM.
%left JOIN.
input ::= expr alias.
input ::= ID JOIN END.
alias ::= ID.
alias ::= .
expr ::= ID. [ATOM]
expr ::= expr op expr. [JOIN]
op ::= JOIN.
`
		for _, policy := range []string{"first", "longest"} {
			_, err := parseAndConvert(grammar, ConvertOptions{ChoicePolicy: policy})
			if err == nil || !strings.Contains(err.Error(), "test.y:4:1: caller input of expr expr overlaps nonterminal infix operator lead JOIN") {
				t.Fatalf("%s: expected early caller shift refusal, got %v", policy, err)
			}
		}
	})
	t.Run("blocked", func(t *testing.T) {
		grammar := strings.Replace(src, "%left JOIN.", "%nonassoc JOIN.\n%left HIGH.", 1)
		grammar = strings.Replace(grammar, "[JOIN]", "[HIGH]", 1) + "expr ::= expr HIGH expr. [JOIN]\n"
		_, err := parseAndConvert(grammar, ConvertOptions{})
		if err == nil || !strings.Contains(err.Error(), "test.y:4:1: caller input") {
			t.Fatalf("expected source-located refusal, got %v", err)
		}
	})
	t.Run("shared-expression", func(t *testing.T) {
		const twoLeads = `%fallback ID JOIN.
%fallback VALUE SECOND.
%left ATOM.
%left JOIN SECOND.
input ::= expr alias.
input ::= ID SECOND END.
alias ::= ID.
alias ::= .
expr ::= ID. [ATOM]
expr ::= VALUE. [ATOM]
expr ::= expr op expr. [JOIN]
op ::= JOIN.
op ::= SECOND.
`
		multi := strings.Replace(src, "%left JOIN.", "%left ATOM.\n%left JOIN.", 1)
		multi = strings.Replace(multi, "expr ::= ID.", "expr ::= ID. [ATOM]", 1) + "other ::= expr.\n"
		for _, policy := range []string{"first", "longest"} {
			for _, roots := range [][]string{{"input", "other"}, {"other", "input"}} {
				opts := ConvertOptions{Roots: roots, ChoicePolicy: policy}
				if _, err := parseAndConvert(multi, opts); err != nil {
					t.Fatal(err)
				}
				_, err := parseAndConvert(multi+"other ::= ID JOIN END.\n", opts)
				if err == nil || !strings.Contains(err.Error(), "test.y:4:1: caller input") {
					t.Fatalf("%s %v: expected cross-root refusal, got %v", policy, roots, err)
				}
			}
			_, err := parseAndConvert(twoLeads, ConvertOptions{ChoicePolicy: policy})
			if err == nil || !strings.Contains(err.Error(), "test.y:5:1: caller input") {
				t.Fatalf("%s: expected second lead refusal, got %v", policy, err)
			}
		}
	})
	t.Run("other-root", func(t *testing.T) {
		grammar := src + "other ::= expr JOIN END.\n"
		for _, roots := range [][]string{{"input", "other"}, {"other", "input"}} {
			_, err := parseAndConvert(grammar, ConvertOptions{Roots: roots})
			if err == nil || !strings.Contains(err.Error(), "caller other") {
				t.Fatalf("expected direct overlap refusal, got %v", err)
			}
		}
	})
}
