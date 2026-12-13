package pegimport

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(filepath.Dir(file))
}

// buildAndRunGenerated compiles the converted Prosa fragment + bindings via
// fragments.Compile + gogen.Generate and executes a Go test against the
// generated parser using LeafKit's real runtime.
func buildAndRunGenerated(t *testing.T, gramSrc string, opts ConvertOptions, rootRule string, overrideBindings func(*gogen.Bindings), testSrc string) {
	t.Helper()
	g, err := Parse(gramSrc)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	res, err := Convert(g, opts)
	if err != nil {
		t.Fatalf("Convert failed: %v\nreport: %+v", err, res.Report)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected Compilable=true, got report: %+v", res.Report)
	}
	bRaw, err := GenerateTokenBindings(res.Report.ExternalTokens, res.Report.ChoicePolicy)
	if err != nil {
		t.Fatalf("GenerateTokenBindings failed: %v", err)
	}
	bindings, err := gogen.ReadBindings(bytes.NewReader(bRaw))
	if err != nil {
		t.Fatalf("gogen.ReadBindings failed: %v\n%s", err, bRaw)
	}
	if overrideBindings != nil {
		overrideBindings(bindings)
	}

	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "gen.prosa")
	if err := os.WriteFile(prosaPath, []byte(res.Prosa), 0644); err != nil {
		t.Fatal(err)
	}
	prog, err := f.Compile(prosaPath, f.Options{
		Selected: rootRule,
		External: bindings.External(),
	})
	if err != nil {
		t.Fatalf("fragments.Compile failed: %v\n--- prosa ---\n%s", err, res.Prosa)
	}
	goCode, err := gogen.Generate(prog, gogen.Options{
		Package:      "pegfixture",
		Bindings:     bindings,
		ChoicePolicy: res.Report.ChoicePolicy,
	})
	if err != nil {
		t.Fatalf("gogen.Generate failed: %v\n--- prosa ---\n%s", err, res.Prosa)
	}

	// Copy go.mod / go.sum from repo root so offline module resolution matches.
	root := repoRoot(t)
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	goSum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	modContent := strings.Replace(string(goMod), "module github.com/xiam/prosa", "module pegfixture", 1)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(modContent), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), goSum, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "parser_gen.go"), goCode, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "parser_test.go"), []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-count=1", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated parser test failed: %v\n%s\n--- prosa ---\n%s\n--- go ---\n%s", err, out, res.Prosa, goCode)
	}
}

const runtimeHarnessHeader = `package pegfixture

import (
	"fmt"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type sliceSrc struct{ toks []p.Token }

func (*sliceSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*sliceSrc) DiscardBefore(int)              {}
func (s *sliceSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte < len(s.toks) {
		tk := s.toks[m.Byte]
		tk.Span = tree.Span{Source: "test", Start: m.Byte, End: m.Byte + 1}
		return p.Read{Status: p.TokenReady, Token: tk, Next: p.Mark{Byte: m.Byte + 1}}, nil
	}
	return p.Read{Status: p.EndOfInput, Next: m}, nil
}

type node struct{ env tree.Envelope }

func (n *node) Info() tree.Envelope       { return n.env }
func (*node) Child(int) (tree.Node, bool) { return nil, false }

func runToks(t *testing.T, rule p.Rule, toks ...p.Token) error {
	t.Helper()
	g := p.Grammar{
		Start: "entry",
		Rules: map[string]p.Rule{
			"entry": rule,
		},
	}
	eng, err := p.Configure(g, p.Builders[*node]{
		Node:  func(b p.Build[*node]) (*node, error) { return &node{env: tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File:  func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{env: tree.NewEnvelope("file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse error: %v", prob) },
	}, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, status, err := eng.Start(&sliceSrc{toks: toks}, "").Run()
	if err != nil {
		return err
	}
	if status != p.Done {
		return fmt.Errorf("status=%v", status)
	}
	return nil
}

func kinds(ks ...string) []p.Token {
	out := make([]p.Token, len(ks))
	for i, k := range ks {
		out[i] = p.Token{Kind: p.TokenKind(k), Text: k}
	}
	return out
}
`

// TestEndToEndPEGOrderedChoiceAndQuantifierRollback verifies acceptance criteria (a)-(f).
func TestEndToEndPEGOrderedChoiceAndQuantifierRollback(t *testing.T) {
	gram := `
suite: shared_prefix | opt_roll | many_roll | plus_roll | gather_trail | first_wins
shared_prefix: 'a'+ 'x' | 'a'+ 'y'
opt_roll: ('a' 'b')? 'a'
many_roll: ('a' 'b')* 'a'
plus_roll: ('a' 'b')+ 'a'
gather_trail: stmt !';' NL | ';'.stmt+ [';'] NL
stmt: 'a'
first_wins: 'a' | 'a' 'b'
`
	testSrc := runtimeHarnessHeader + `
func TestRollbackSuite(t *testing.T) {
	// (a) Shared variable-length prefix rollback across choice arms
	if err := runToks(t, Prosashared_prefix(), kinds("SQ_a", "SQ_a", "SQ_a", "SQ_x")...); err != nil {
		t.Fatalf("(a) arm 1 failed: %v", err)
	}
	if err := runToks(t, Prosashared_prefix(), kinds("SQ_a", "SQ_a", "SQ_a", "SQ_y")...); err != nil {
		t.Fatalf("(a) arm 2 rollback failed: %v", err)
	}

	// (b) Partially consumed optional rollback: ('a' 'b')? 'a' on 'a' and 'a b a'
	if err := runToks(t, Prosaopt_roll(), kinds("SQ_a")...); err != nil {
		t.Fatalf("(b) opt on [a] failed: %v", err)
	}
	if err := runToks(t, Prosaopt_roll(), kinds("SQ_a", "SQ_b", "SQ_a")...); err != nil {
		t.Fatalf("(b) opt on [a b a] failed: %v", err)
	}

	// (c) Partially consumed final repetition rollback: ('a' 'b')* 'a' and ('a' 'b')+ 'a'
	if err := runToks(t, Prosamany_roll(), kinds("SQ_a")...); err != nil {
		t.Fatalf("(c) many on [a] failed: %v", err)
	}
	if err := runToks(t, Prosamany_roll(), kinds("SQ_a", "SQ_b", "SQ_a")...); err != nil {
		t.Fatalf("(c) many on [a b a] failed: %v", err)
	}
	if err := runToks(t, Prosaplus_roll(), kinds("SQ_a", "SQ_b", "SQ_a")...); err != nil {
		t.Fatalf("(c) plus on [a b a] failed: %v", err)
	}

	// (d) Gather followed by optional trailing delimiter: stmt !';' NL | ';'.stmt+ [';'] NL
	for _, tc := range []struct {
		name string
		toks []string
	}{
		{"a_nl", []string{"SQ_a", "NL"}},
		{"a_semi_a_nl", []string{"SQ_a", "SQ_u_3b", "SQ_a", "NL"}},
		{"a_semi_a_semi_nl", []string{"SQ_a", "SQ_u_3b", "SQ_a", "SQ_u_3b", "NL"}},
		{"a_semi_nl", []string{"SQ_a", "SQ_u_3b", "NL"}},
	} {
		if err := runToks(t, Prosagather_trail(), kinds(tc.toks...)...); err != nil {
			t.Fatalf("(d) gather %s failed: %v", tc.name, err)
		}
	}

	// (e) Locally succeeding first arm wins over later longer arm (Policy: p.First)
	if err := runToks(t, Prosafirst_wins(), kinds("SQ_a", "SQ_b")...); err == nil {
		t.Fatalf("(e) expected First_wins on [a b] to fail EOF check because first arm 'a' won")
	}
	if err := runToks(t, p.Seq(Prosafirst_wins(), p.Tok(p.Kind("SQ_b"))), kinds("SQ_a", "SQ_b")...); err != nil {
		t.Fatalf("(e) expected First_wins + 'b' on [a b] to succeed: %v", err)
	}
}
`
	buildAndRunGenerated(t, gram, ConvertOptions{}, "suite", nil, testSrc)

	// (f) Explicit-cut (~) and forced-error (&&) fail closed with exact rule and 1-based line anchors.
	t.Run("fail_closed_cut_and_forced_error", func(t *testing.T) {
		cutGram := "root:\n    | 'a' ~ 'b'\n    | 'a' 'c'\n"
		g, err := Parse(cutGram)
		if err != nil {
			t.Fatal(err)
		}
		res, convErr := Convert(g, ConvertOptions{})
		if convErr == nil || res.Report.Compilable {
			t.Fatalf("expected fail-closed on ~, got compilable=%v err=%v", res.Report.Compilable, convErr)
		}
		if len(res.Report.UnsupportedCuts) != 1 || res.Report.UnsupportedCuts[0].Rule != "root" || res.Report.UnsupportedCuts[0].Line != 2 {
			t.Fatalf("unexpected UnsupportedCuts: %+v", res.Report.UnsupportedCuts)
		}

		forcedGram := "root:\n    | 'a' &&'b'\n    | 'a' 'c'\n"
		g2, err := Parse(forcedGram)
		if err != nil {
			t.Fatal(err)
		}
		res2, convErr2 := Convert(g2, ConvertOptions{})
		if convErr2 == nil || res2.Report.Compilable {
			t.Fatalf("expected fail-closed on &&, got compilable=%v err=%v", res2.Report.Compilable, convErr2)
		}
		if len(res2.Report.UnsupportedForcedErrors) != 1 || res2.Report.UnsupportedForcedErrors[0].Rule != "root" || res2.Report.UnsupportedForcedErrors[0].Line != 2 {
			t.Fatalf("unexpected UnsupportedForcedErrors: %+v", res2.Report.UnsupportedForcedErrors)
		}

		// Site-level relaxation: acknowledging line 2 succeeds when only line 2 has ~,
		// while an unacknowledged second site on line 3 STILL fails closed!
		twoCuts := "root:\n    | 'a' ~ 'b'\n    | 'c' ~ 'd'\n"
		g3, err := Parse(twoCuts)
		if err != nil {
			t.Fatal(err)
		}
		partialManifest := &SelectManifest{
			RelaxedCutRules: []RelaxedSiteDecl{
				{Rule: "root", Line: 2, Justification: "verified backtracking equivalence on arm 0"},
			},
		}
		res3, convErr3 := Convert(g3, ConvertOptions{Manifest: partialManifest})
		if convErr3 == nil || res3.Report.Compilable {
			t.Fatalf("expected unacknowledged line 3 ~ to still fail closed, got compilable=%v err=%v", res3.Report.Compilable, convErr3)
		}
		if len(res3.Report.RelaxedCuts) != 1 || res3.Report.RelaxedCuts[0].Line != 2 {
			t.Fatalf("expected 1 relaxed cut at line 2, got %+v", res3.Report.RelaxedCuts)
		}
		if len(res3.Report.UnsupportedCuts) != 1 || res3.Report.UnsupportedCuts[0].Line != 3 {
			t.Fatalf("expected 1 unsupported cut at line 3, got %+v", res3.Report.UnsupportedCuts)
		}

		// Excluding the alt with ~ via manifest succeeds cleanly.
		exclManifest := &SelectManifest{
			ExcludeAlts: map[string][]int{"root": {0}},
		}
		res4, convErr4 := Convert(g, ConvertOptions{Manifest: exclManifest})
		if convErr4 != nil || !res4.Report.Compilable {
			t.Fatalf("expected manifest exclusion of ~ alt to compile, got err=%v report=%+v", convErr4, res4.Report)
		}
	})
}

// TestDistinctSingleVsDoubleQuotedLiteralsAndAnnotatedCapture verifies single/double literal categories and annotated capture stripping.
func TestDistinctSingleVsDoubleQuotedLiteralsAndAnnotatedCapture(t *testing.T) {
	gram := `
prog:
    | a[stmt_list*]=stmt_rule
stmt_rule:
    | 'kw' IDENT
    | "soft" IDENT
    | IDENT '=' IDENT
`
	g, err := Parse(gram)
	if err != nil {
		t.Fatal(err)
	}
	if g.StrippedAnnotatedCaptures != 1 {
		t.Fatalf("expected 1 stripped annotated capture, got %d", g.StrippedAnnotatedCaptures)
	}
	res, err := Convert(g, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}

	// Verify report records distinct literal categories for 'kw' (single) vs "soft" (double).
	foundSQ, foundDQ := false, false
	for _, lb := range res.Report.LiteralBindings {
		if lb.Value == "kw" && lb.LiteralCategory == LiteralSingle && lb.TokenName == "SQ_kw" {
			foundSQ = true
		}
		if lb.Value == "soft" && lb.LiteralCategory == LiteralDouble && lb.TokenName == "DQ_soft" {
			foundDQ = true
		}
	}
	if !foundSQ || !foundDQ {
		t.Fatalf("expected distinct SQ_kw (single) and DQ_soft (double) in LiteralBindings: %+v", res.Report.LiteralBindings)
	}

	// Also verify that identical spelling in single vs double quotes ('dup' vs "dup") NEVER flattens!
	dupGram := "r: 'dup' | \"dup\"\n"
	dg, err := Parse(dupGram)
	if err != nil {
		t.Fatal(err)
	}
	dres, err := Convert(dg, ConvertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(dres.Report.LiteralBindings) != 2 {
		t.Fatalf("expected 2 independent literal bindings for 'dup' vs \"dup\", got %+v", dres.Report.LiteralBindings)
	}
	if dres.Report.LiteralBindings[0].TokenName == dres.Report.LiteralBindings[1].TokenName {
		t.Fatalf("flattened single and double quoted literal to same token name: %+v", dres.Report.LiteralBindings)
	}

	// Compile generated Go parser where host binds DQ_soft contextually as IDENT with word "soft",
	// proving "soft" is accepted as an ordinary IDENT in `IDENT '=' IDENT` AND matches in `"soft" IDENT`!
	testSrc := runtimeHarnessHeader + `
func TestSoftKeywordContextRuntime(t *testing.T) {
	// 1. Single-quoted reserved keyword rule: 'kw' IDENT
	if err := runToks(t, Prosaprog(), p.Token{Kind: "SQ_kw", Text: "kw"}, p.Token{Kind: "IDENT", Text: "x"}); err != nil {
		t.Fatalf("reserved 'kw' rule failed: %v", err)
	}
	// 2. Double-quoted contextual/soft keyword rule: "soft" IDENT
	if err := runToks(t, Prosaprog(), p.Token{Kind: "IDENT", Text: "soft"}, p.Token{Kind: "IDENT", Text: "target"}); err != nil {
		t.Fatalf("contextual \"soft\" rule failed: %v", err)
	}
	// 3. Same spelling "soft" used as an ordinary IDENT in a non-soft-keyword rule: IDENT '=' IDENT
	if err := runToks(t, Prosaprog(), p.Token{Kind: "IDENT", Text: "soft"}, p.Token{Kind: "SQ_u_3d", Text: "="}, p.Token{Kind: "IDENT", Text: "soft"}); err != nil {
		t.Fatalf("ordinary IDENT with text 'soft' failed: %v", err)
	}
	// 4. Single-quoted reserved keyword token SQ_kw is NOT accepted as an ordinary IDENT.
	if err := runToks(t, Prosaprog(), p.Token{Kind: "SQ_kw", Text: "kw"}, p.Token{Kind: "SQ_u_3d", Text: "="}, p.Token{Kind: "IDENT", Text: "x"}); err == nil {
		t.Fatalf("expected reserved SQ_kw to be rejected in ordinary IDENT assignment context")
	}
}
`
	buildAndRunGenerated(t, gram, ConvertOptions{}, "prog", func(b *gogen.Bindings) {
		b.Operands["DQ_soft"] = gogen.Operand{
			Kind:    "token",
			Rule:    `p.Seq(p.At(p.Kind("IDENT")), p.Tok(p.Word("soft")))`,
			Pattern: `p.Word("soft")`,
		}
	}, testSrc)
}

// TestLeftRecursionLoweringAndLookaheadInlining verifies direct left-recursion lowering and single-token lookahead inlining.
func TestLeftRecursionLoweringAndLookaheadInlining(t *testing.T) {
	// Direct left-recursion lowering + pure single-token lookahead helper rule inlining,
	// executed end-to-end in a generated Go parser!
	gram := `
expr:
    | primary !openers
primary:
    | primary '.' NAME
    | primary '(' ')'
    | NAME
openers:
    | '('
    | '['
    | '.'
`
	g, err := Parse(gram)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if len(res.Report.LoweredLeftRecursion) != 1 || res.Report.LoweredLeftRecursion[0].Rule != "primary" {
		t.Fatalf("expected primary direct left-recursion lowering, got %+v", res.Report.LoweredLeftRecursion)
	}
	if !strings.Contains(res.Prosa, "!(SQ_u_28 | SQ_u_5b | SQ_u_2e)") {
		t.Fatalf("expected inlined lookahead helper in Prosa output:\n%s", res.Prosa)
	}

	testSrc := runtimeHarnessHeader + `
func TestDirectLeftRecAndLookaheadRuntime(t *testing.T) {
	// NAME '.' NAME '(' ')' followed by EOF passes !openers
	if err := runToks(t, ProsaR_expr(), kinds("NAME", "SQ_u_2e", "NAME", "SQ_u_28", "SQ_u_29")...); err != nil {
		t.Fatalf("chained postfix call failed: %v", err)
	}
	// NAME followed by '[' must fail because !openers rejects '['!
	if err := runToks(t, p.Seq(ProsaR_expr(), p.Tok(p.Kind("SQ_u_5b"))), kinds("NAME", "SQ_u_5b")...); err == nil {
		t.Fatalf("expected !openers to reject trailing '['")
	}
}
`
	buildAndRunGenerated(t, gram, ConvertOptions{}, "R_expr", nil, testSrc)

	// Unlowerable multi-token lookahead fails closed with rule and 1-based line anchor.
	t.Run("unlowerable_multitoken_lookahead", func(t *testing.T) {
		badLA := "start:\n    | &('a' 'b') 'a' 'b'\n"
		g, err := Parse(badLA)
		if err != nil {
			t.Fatal(err)
		}
		res, convErr := Convert(g, ConvertOptions{})
		if convErr == nil || res.Report.Compilable {
			t.Fatalf("expected fail-closed on multi-token lookahead, got compilable=%v err=%v", res.Report.Compilable, convErr)
		}
		if len(res.Report.UnsupportedLookaheads) != 1 || res.Report.UnsupportedLookaheads[0].Rule != "start" || res.Report.UnsupportedLookaheads[0].Line != 2 {
			t.Fatalf("unexpected UnsupportedLookaheads: %+v", res.Report.UnsupportedLookaheads)
		}
	})

	// Unlowerable indirect left-recursive cycle through nullable prefix and zero-width lookahead.
	t.Run("unlowerable_indirect_left_recursion_across_nullable_and_lookahead", func(t *testing.T) {
		cycGram := `a:
    | b 'x'
b:
    | opt_p &'k' a 'y'
    | 'z'
opt_p:
    | 'p'?
`
		g, err := Parse(cycGram)
		if err != nil {
			t.Fatal(err)
		}
		res, convErr := Convert(g, ConvertOptions{})
		if convErr == nil || res.Report.Compilable {
			t.Fatalf("expected indirect left-recursive cycle to fail closed, got compilable=%v err=%v", res.Report.Compilable, convErr)
		}
		if len(res.Report.LeftRecursiveCycles) != 1 || len(res.Report.LeftRecursiveCycles[0].Rules) != 2 {
			t.Fatalf("unexpected LeftRecursiveCycles: %+v", res.Report.LeftRecursiveCycles)
		}
		if res.Report.LeftRecursiveCycles[0].Rules[0].Rule != "a" || res.Report.LeftRecursiveCycles[0].Rules[0].Line != 1 ||
			res.Report.LeftRecursiveCycles[0].Rules[1].Rule != "b" || res.Report.LeftRecursiveCycles[0].Rules[1].Line != 3 {
			t.Fatalf("unexpected cycle anchors: %+v", res.Report.LeftRecursiveCycles[0].Rules)
		}
	})

	// Base alternative before recursive alternative changes PEG language if reordered -> fail closed!
	t.Run("base_before_recursive_fails_closed_while_recursive_first_lowers", func(t *testing.T) {
		baseFirst := "start: chain 'z'\nchain: 'a' | chain 'b'\n"
		g, err := Parse(baseFirst)
		if err != nil {
			t.Fatal(err)
		}
		res, convErr := Convert(g, ConvertOptions{})
		if convErr == nil || res.Report.Compilable {
			t.Fatalf("expected base-before-recursive left recursion to fail closed, got compilable=%v err=%v", res.Report.Compilable, convErr)
		}
		if len(res.Report.LoweredLeftRecursion) != 0 {
			t.Fatalf("must not lower base-before-recursive rule, got %+v", res.Report.LoweredLeftRecursion)
		}
		if len(res.Report.LeftRecursiveCycles) != 1 || res.Report.LeftRecursiveCycles[0].Rules[0].Rule != "chain" || res.Report.LeftRecursiveCycles[0].Rules[0].Line != 2 {
			t.Fatalf("unexpected LeftRecursiveCycles: %+v", res.Report.LeftRecursiveCycles)
		}

		// Recursive-first form lowers cleanly and parses both "a z" and "a b z".
		recFirst := "start: chain 'z'\nchain: chain 'b' | 'a'\n"
		testRec := runtimeHarnessHeader + `
func TestRecFirstChain(t *testing.T) {
	if err := runToks(t, Prosastart(), kinds("SQ_a", "SQ_z")...); err != nil {
		t.Fatalf("a z failed: %v", err)
	}
	if err := runToks(t, Prosastart(), kinds("SQ_a", "SQ_b", "SQ_z")...); err != nil {
		t.Fatalf("a b z failed: %v", err)
	}
	if err := runToks(t, Prosastart(), kinds("SQ_z")...); err == nil {
		t.Fatalf("expected z to be rejected")
	}
	if err := runToks(t, Prosastart(), kinds("SQ_b", "SQ_z")...); err == nil {
		t.Fatalf("expected b z to be rejected")
	}
}
`
		buildAndRunGenerated(t, recFirst, ConvertOptions{}, "start", nil, testRec)

		// Nullable base arm (seed can match empty) must fail closed rather than accepting z / b z!
		nullableBase := "start: chain 'z'\nchain: chain 'b' | ['a']\n"
		gn, err := Parse(nullableBase)
		if err != nil {
			t.Fatal(err)
		}
		resN, convErrN := Convert(gn, ConvertOptions{})
		if convErrN == nil || resN.Report.Compilable {
			t.Fatalf("expected nullable-base left recursion to fail closed, got compilable=%v err=%v", resN.Report.Compilable, convErrN)
		}
		if len(resN.Report.LoweredLeftRecursion) != 0 {
			t.Fatalf("must not lower nullable-base left recursion, got %+v", resN.Report.LoweredLeftRecursion)
		}
		if len(resN.Report.LeftRecursiveCycles) != 1 || resN.Report.LeftRecursiveCycles[0].Rules[0].Rule != "chain" || resN.Report.LeftRecursiveCycles[0].Rules[0].Line != 2 {
			t.Fatalf("unexpected LeftRecursiveCycles for nullable base: %+v", resN.Report.LeftRecursiveCycles)
		}
	})
}

func TestEquivalentLiteralEscapesShareBindingIdentity(t *testing.T) {
	gram := "start: '\\u00e9' | 'é' | '\\xe9' | '\\U000000e9' | \"\\u00e9\" | \"é\" | \"\\xe9\"\n"
	g, err := Parse(gram)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	res, err := Convert(g, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if len(res.Report.LiteralBindings) != 2 {
		t.Fatalf("expected exactly 2 literal bindings (1 single, 1 double), got %+v", res.Report.LiteralBindings)
	}
	var sq, dq *LiteralBindingRef
	for i := range res.Report.LiteralBindings {
		lb := &res.Report.LiteralBindings[i]
		if lb.LiteralCategory == LiteralSingle {
			sq = lb
		} else if lb.LiteralCategory == LiteralDouble {
			dq = lb
		}
	}
	if sq == nil || dq == nil {
		t.Fatalf("expected both single and double categories, got %+v", res.Report.LiteralBindings)
	}
	if sq.Value != "é" || dq.Value != "é" {
		t.Fatalf("expected decoded value \"é\", got sq=%q dq=%q", sq.Value, dq.Value)
	}
	if sq.TokenName == dq.TokenName {
		t.Fatalf("single and double literal categories must retain distinct token names: %+v", res.Report.LiteralBindings)
	}
	// Verify JSON serialization preserves valid UTF-8 "é" (not U+FFFD).
	j, err := json.Marshal(res.Report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(j), "\ufffd") {
		t.Fatalf("report JSON contains replacement char U+FFFD: %s", j)
	}

	// Verify octal escapes ('\012' == '\n', '\0' == '\x00', '\377' == '\u00ff') share one binding per category.
	octGram := "start: '\\012' | '\\n' | \"\\012\" | \"\\n\" | '\\0' | '\\x00' | '\\377' | '\\u00ff'\n"
	og, err := Parse(octGram)
	if err != nil {
		t.Fatalf("Parse octal failed: %v", err)
	}
	ores, err := Convert(og, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert octal failed: %v", err)
	}
	if len(ores.Report.LiteralBindings) != 4 {
		t.Fatalf("expected 4 deduplicated literal bindings (SQ LF, DQ LF, SQ NUL, SQ U+00FF), got %+v", ores.Report.LiteralBindings)
	}
	foundSQLF, foundDQLF := false, false
	for _, lb := range ores.Report.LiteralBindings {
		if lb.Value == "\n" && lb.LiteralCategory == LiteralSingle && lb.TokenName == "SQ_u_0a" {
			foundSQLF = true
		}
		if lb.Value == "\n" && lb.LiteralCategory == LiteralDouble && lb.TokenName == "DQ_u_0a" {
			foundDQLF = true
		}
	}
	if !foundSQLF || !foundDQLF {
		t.Fatalf("expected SQ_u_0a and DQ_u_0a for \\012 / \\n, got %+v", ores.Report.LiteralBindings)
	}
}

func TestManifestInventoryReconciliationAndDeterminism(t *testing.T) {
	gram := `
start:
    | kept_rule
    | dropped_rule
kept_rule:
    | 'a'
    | 'b'
dropped_rule:
    | 'c'
unused_rule:
    | 'd'
`
	m := &SelectManifest{
		Roots:        []string{"start"},
		ExcludeRules: []string{"dropped_rule"},
		ExcludeAlts:  map[string][]int{"kept_rule": {1}},
	}
	g, err := Parse(gram)
	if err != nil {
		t.Fatal(err)
	}
	res1, err := Convert(g, ConvertOptions{Manifest: m, ReportDetail: ReportDetailFull, InputSHA256: SHA256Hex([]byte(gram))})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := Convert(g, ConvertOptions{Manifest: m, ReportDetail: ReportDetailFull, InputSHA256: SHA256Hex([]byte(gram))})
	if err != nil {
		t.Fatal(err)
	}
	if res1.Prosa != res2.Prosa {
		t.Fatalf("non-deterministic Prosa output")
	}
	j1, _ := json.MarshalIndent(res1.Report, "", "  ")
	j2, _ := json.MarshalIndent(res2.Report, "", "  ")
	if !bytes.Equal(j1, j2) {
		t.Fatalf("non-deterministic report JSON")
	}
	if res1.Report.RetainedRuleCount+res1.Report.ExcludedRuleCount != res1.Report.TotalOriginalRules {
		t.Fatalf("rule accounting mismatch: retained=%d excluded=%d total=%d", res1.Report.RetainedRuleCount, res1.Report.ExcludedRuleCount, res1.Report.TotalOriginalRules)
	}
	if res1.Report.RetainedAltCount+res1.Report.ExcludedAltCount != res1.Report.TotalOriginalAlts {
		t.Fatalf("alt accounting mismatch: retained=%d excluded=%d total=%d", res1.Report.RetainedAltCount, res1.Report.ExcludedAltCount, res1.Report.TotalOriginalAlts)
	}
}

func TestConvertRawTripleLiteralsAndActionEquivalence(t *testing.T) {
	// Raw literal r'\n' emits single operand SQ_u_5c6e (2-byte `\n`), not `r SQ_u_0a`.
	gRaw, err := Parse("start: r'\\n' ENDMARKER\n")
	if err != nil {
		t.Fatalf("Parse raw failed: %v", err)
	}
	resRaw, err := Convert(gRaw, ConvertOptions{})
	if err != nil || !resRaw.Report.Compilable {
		t.Fatalf("Convert raw failed: err=%v report=%+v", err, resRaw.Report)
	}
	if !strings.Contains(resRaw.Prosa, "node start = SQ_u_5c6e ENDMARKER") {
		t.Fatalf("expected `node start = SQ_u_5c6e ENDMARKER`, got:\n%s", resRaw.Prosa)
	}
	if len(resRaw.Report.LiteralBindings) != 1 || resRaw.Report.LiteralBindings[0].TokenName != "SQ_u_5c6e" || resRaw.Report.LiteralBindings[0].Value != `\n` || resRaw.Report.LiteralBindings[0].LiteralCategory != LiteralSingle {
		t.Fatalf("unexpected raw literal bindings: %+v", resRaw.Report.LiteralBindings)
	}

	// Spaced `r '\n'` retains `r` rule ref plus decoded LF SQ_u_0a.
	gSpaced, err := Parse("start: r '\\n' ENDMARKER\nr: 'x'\n")
	if err != nil {
		t.Fatalf("Parse spaced failed: %v", err)
	}
	resSpaced, err := Convert(gSpaced, ConvertOptions{})
	if err != nil || !resSpaced.Report.Compilable {
		t.Fatalf("Convert spaced failed: err=%v report=%+v", err, resSpaced.Report)
	}
	if !strings.Contains(resSpaced.Prosa, "node start = r SQ_u_0a ENDMARKER") {
		t.Fatalf("expected `node start = r SQ_u_0a ENDMARKER`, got:\n%s", resSpaced.Prosa)
	}

	// Triple-quoted literals emit a single faithful operand with preserved quote category.
	for _, tc := range []struct {
		src  string
		tok  string
		cat  LiteralCategory
		line string
	}{
		{"start: '''a''' ENDMARKER\n", "SQ_a", LiteralSingle, "node start = SQ_a ENDMARKER"},
		{"start: \"\"\"a\"\"\" ENDMARKER\n", "DQ_a", LiteralDouble, "node start = DQ_a ENDMARKER"},
	} {
		g, err := Parse(tc.src)
		if err != nil {
			t.Fatalf("Parse %q failed: %v", tc.src, err)
		}
		res, err := Convert(g, ConvertOptions{})
		if err != nil || !res.Report.Compilable {
			t.Fatalf("Convert %q failed: err=%v report=%+v", tc.src, err, res.Report)
		}
		if !strings.Contains(res.Prosa, tc.line) {
			t.Fatalf("expected %q in Prosa, got:\n%s", tc.line, res.Prosa)
		}
		if len(res.Report.LiteralBindings) != 1 || res.Report.LiteralBindings[0].TokenName != tc.tok || res.Report.LiteralBindings[0].Value != "a" || res.Report.LiteralBindings[0].LiteralCategory != tc.cat {
			t.Fatalf("unexpected triple-quoted literal bindings for %q: %+v", tc.src, res.Report.LiteralBindings)
		}
	}

	// Valid actions with `//` floor division and triple-quoted `"""...} ..."""` produce
	// byte-identical Prosa to the action-free grammar while preserving following rule line numbers.
	baseSrc := "start: 'a' follow ENDMARKER\nfollow: 'b'\n"
	gBase, err := Parse(baseSrc)
	if err != nil {
		t.Fatal(err)
	}
	resBase, err := Convert(gBase, ConvertOptions{ReportDetail: ReportDetailFull})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		src  string
	}{
		{"floor_div", "start: 'a' follow ENDMARKER { 8 // 2 }\nfollow: 'b'\n"},
		{"triple_quoted_brace", "start: 'a' follow ENDMARKER { \"\"\"a\" } b\"\"\" }\nfollow: 'b'\n"},
		{"interpolated_nested_quotes", "start: 'a' follow ENDMARKER { f\"{ \"} EXTRA #text\" }\" }\nfollow: 'b'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			res, err := Convert(g, ConvertOptions{ReportDetail: ReportDetailFull})
			if err != nil || !res.Report.Compilable {
				t.Fatalf("Convert failed: err=%v report=%+v", err, res.Report)
			}
			if res.Report.StrippedActions != 1 {
				t.Fatalf("expected 1 stripped action, got %d", res.Report.StrippedActions)
			}
			if res.Prosa != resBase.Prosa {
				t.Fatalf("Prosa mismatch vs action-free source:\ngot:\n%s\nwant:\n%s", res.Prosa, resBase.Prosa)
			}
			foundFollowLine2 := false
			for _, rr := range res.Report.RetainedRules {
				if rr.Rule == "follow" && rr.Line == 2 {
					foundFollowLine2 = true
				}
			}
			if !foundFollowLine2 {
				t.Fatalf("expected follow rule anchored at line 2 in RetainedRules, got %+v", res.Report.RetainedRules)
			}
		})
	}

	// Exact two-rule CLI reproduction with explicit -roots start,next:
	// start must emit only SQ_a (no leaked EXTRA) and next must retain line 2.
	interpGram := "start: 'a' { f\"{ \"} EXTRA #text\" }\" }\nnext: 'b'\n"
	gi, err := Parse(interpGram)
	if err != nil {
		t.Fatalf("Parse interpolated two-rule fixture failed: %v", err)
	}
	resi, err := Convert(gi, ConvertOptions{
		Roots:        []string{"start", "next"},
		ReportDetail: ReportDetailFull,
	})
	if err != nil || !resi.Report.Compilable {
		t.Fatalf("Convert interpolated two-rule fixture failed: err=%v report=%+v", err, resi.Report)
	}
	if strings.Contains(resi.Prosa, "EXTRA") {
		t.Fatalf("interpolated action leaked EXTRA into Prosa:\n%s", resi.Prosa)
	}
	if !strings.Contains(resi.Prosa, "node start = SQ_a\n") || !strings.Contains(resi.Prosa, "node next = SQ_b\n") {
		t.Fatalf("unexpected emitted Prosa:\n%s", resi.Prosa)
	}
	if resi.Report.StrippedActions != 1 {
		t.Fatalf("expected 1 stripped action, got %d", resi.Report.StrippedActions)
	}
	foundNextLine2 := false
	for _, rr := range resi.Report.RetainedRules {
		if rr.Rule == "next" && rr.Line == 2 {
			foundNextLine2 = true
		}
	}
	if !foundNextLine2 {
		t.Fatalf("expected next rule anchored at line 2, got %+v", resi.Report.RetainedRules)
	}
}
