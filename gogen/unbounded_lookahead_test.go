package gogen

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestUnboundedLookaheadValidationAndImports(t *testing.T) {
	dir := t.TempDir()
	gramPath := put(t, dir, "g.prosa", `language Test
root Start = A B | A C
node SeqOnly = A B
`)
	fragPath := put(t, dir, "frag.prosa", `node Start = A B | A C
node SeqOnly = A B
`)

	baseOperands := map[string]Operand{
		"A": {Kind: "token", Rule: `p.Tok(p.Kind("A"))`, Pattern: `p.Kind("A")`},
		"B": {Kind: "token", Rule: `p.Tok(p.Kind("B"))`, Pattern: `p.Kind("B")`},
		"C": {Kind: "token", Rule: `p.Tok(p.Kind("C"))`, Pattern: `p.Kind("C")`},
	}

	t.Run("rejects defaultRules unboundedLookahead with lookahead > 0", func(t *testing.T) {
		b := &Bindings{
			Operands:     baseOperands,
			DefaultRules: &DefaultRules{UnboundedLookahead: true, Lookahead: 2},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected BindingError for mutually exclusive lookahead, got %v", err)
		}
	})

	t.Run("rejects defaultRules unboundedLookahead with choicePolicy longest", func(t *testing.T) {
		b := &Bindings{
			Operands:     baseOperands,
			DefaultRules: &DefaultRules{UnboundedLookahead: true, ChoicePolicy: "longest"},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "choicePolicy first") {
			t.Fatalf("expected BindingError for longest policy, got %v", err)
		}
	})

	t.Run("rejects defaultRules unboundedLookahead with options choicePolicy longest", func(t *testing.T) {
		b := &Bindings{
			Operands:     baseOperands,
			DefaultRules: &DefaultRules{UnboundedLookahead: true},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b, ChoicePolicy: "longest"})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "choicePolicy first") {
			t.Fatalf("expected BindingError for options longest policy, got %v", err)
		}
	})

	t.Run("rejects rule unboundedLookahead with lookahead > 0", func(t *testing.T) {
		b := &Bindings{
			Operands: baseOperands,
			Rules: map[string]RuleBinding{
				"Start": {Slot: `"Start"`, Kind: `"Start"`, UnboundedLookahead: true, Lookahead: 1},
			},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected BindingError for rule lookahead conflict, got %v", err)
		}
	})

	t.Run("rejects rule unboundedLookahead with choicePolicy longest", func(t *testing.T) {
		b := &Bindings{
			Operands: baseOperands,
			Rules: map[string]RuleBinding{
				"Start": {Slot: `"Start"`, Kind: `"Start"`, UnboundedLookahead: true, ChoicePolicy: "longest"},
			},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "choicePolicy first") {
			t.Fatalf("expected BindingError for rule longest conflict, got %v", err)
		}
	})

	t.Run("rejects rule unboundedLookahead with options choicePolicy longest", func(t *testing.T) {
		b := &Bindings{
			Operands: baseOperands,
			Rules: map[string]RuleBinding{
				"Start": {Slot: `"Start"`, Kind: `"Start"`, UnboundedLookahead: true},
			},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b, ChoicePolicy: "longest"})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "choicePolicy first") {
			t.Fatalf("expected BindingError for rule options longest conflict, got %v", err)
		}
	})

	t.Run("rejects colliding host math import when math is used", func(t *testing.T) {
		b := &Bindings{
			Imports:      map[string]string{"math": "example.com/custommath"},
			Operands:     baseOperands,
			DefaultRules: &DefaultRules{UnboundedLookahead: true},
		}
		_, err := Generate(compile(t, gramPath, "", b), Options{Package: "host", Bindings: b})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "reserves import math") {
			t.Fatalf("expected BindingError for colliding math import, got %v", err)
		}
	})

	t.Run("rejects math parameter shadowing math import on unbounded rule but allows on unaffected rule", func(t *testing.T) {
		badB := &Bindings{
			Operands: baseOperands,
			Rules: map[string]RuleBinding{
				"Start": {
					Slot:               `"Start"`,
					Kind:               `"Start"`,
					UnboundedLookahead: true,
					Parameters:         []Parameter{{Name: "math", Type: "int"}},
					Arguments:          []string{"0"},
				},
				"SeqOnly": {
					Slot: `"SeqOnly"`,
					Kind: `"SeqOnly"`,
				},
			},
		}
		_, err := Generate(compile(t, fragPath, "Start", badB), Options{Package: "host", Bindings: badB})
		var be *BindingError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "parameter math shadows math import") {
			t.Fatalf("expected BindingError for math parameter shadowing, got %v", err)
		}

		// An unaffected rule (no math.MaxInt emitted) can still declare a parameter named math.
		okB := &Bindings{
			Operands: baseOperands,
			Rules: map[string]RuleBinding{
				"Start": {
					Slot:               `"Start"`,
					Kind:               `"Start"`,
					UnboundedLookahead: true,
				},
				"SeqOnly": {
					Slot:               `"SeqOnly"`,
					Kind:               `"SeqOnly"`,
					UnboundedLookahead: true,
					Parameters:         []Parameter{{Name: "math", Type: "int"}},
					Arguments:          []string{"0"},
				},
			},
		}
		code := emit(t, compile(t, fragPath, "SeqOnly", okB), Options{Package: "host", Bindings: okB})
		if !strings.Contains(string(code), "func ProsaSeqOnly(math int)") {
			t.Fatalf("expected unaffected rule to keep math parameter:\n%s", code)
		}
	})

	t.Run("imports math only when emitted", func(t *testing.T) {
		b := &Bindings{
			Operands:     baseOperands,
			DefaultRules: &DefaultRules{UnboundedLookahead: true},
		}
		codeSeq := emit(t, compile(t, fragPath, "SeqOnly", b), Options{Package: "host", Bindings: b})
		for _, imp := range importedPaths(t, codeSeq) {
			if imp == "math" {
				t.Fatalf("sequence-only rule must not import math:\n%s", codeSeq)
			}
		}

		codeChoice := emit(t, compile(t, fragPath, "Start", b), Options{Package: "host", Bindings: b})
		hasMath := false
		for _, imp := range importedPaths(t, codeChoice) {
			if imp == "math" {
				hasMath = true
			}
		}
		if !hasMath {
			t.Fatalf("expected math import for unbounded choice:\n%s", codeChoice)
		}
		if !strings.Contains(string(codeChoice), "Lookahead: math.MaxInt") {
			t.Fatalf("expected Lookahead: math.MaxInt in generated Go:\n%s", codeChoice)
		}
	})

	t.Run("bindings without unboundedLookahead stay byte-identical", func(t *testing.T) {
		b1, err := ReadBindings(strings.NewReader(`{
			"operands": {
				"A": {"kind": "token", "rule": "p.Tok(p.Kind(\"A\"))"},
				"B": {"kind": "token", "rule": "p.Tok(p.Kind(\"B\"))"},
				"C": {"kind": "token", "rule": "p.Tok(p.Kind(\"C\"))"}
			},
			"defaultRules": {"choicePolicy": "first"}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		b2, err := ReadBindings(strings.NewReader(`{
			"operands": {
				"A": {"kind": "token", "rule": "p.Tok(p.Kind(\"A\"))"},
				"B": {"kind": "token", "rule": "p.Tok(p.Kind(\"B\"))"},
				"C": {"kind": "token", "rule": "p.Tok(p.Kind(\"C\"))"}
			},
			"defaultRules": {"choicePolicy": "first", "unboundedLookahead": false}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		c1 := emit(t, compile(t, gramPath, "", b1), Options{Package: "host", Bindings: b1})
		c2 := emit(t, compile(t, gramPath, "", b2), Options{Package: "host", Bindings: b2})
		if !bytes.Equal(c1, c2) {
			t.Fatalf("expected byte-identical output:\n--- c1 ---\n%s\n--- c2 ---\n%s", c1, c2)
		}
		if strings.Contains(string(c1), "math") {
			t.Fatalf("unexpected math reference when unboundedLookahead is false:\n%s", c1)
		}
	})
}

func TestUnboundedLookaheadRuntimeRollback(t *testing.T) {
	dir := t.TempDir()
	gramPath := put(t, dir, "peg_rollback.prosa", `language PegRoll
node SharedPrefix = A+ B | A+ C
node OptRollback = (A B)? A
node ManyRollback = (A B)* A
node PlusRollback = (A B)+ A
node GatherTrail = (Stmt !Semi NL | Stmt (Semi Stmt)* Semi? NL)
node FirstWins = (A | A B)
node Stmt = A
root Suite = SharedPrefix | OptRollback | ManyRollback | PlusRollback | GatherTrail | FirstWins
`)
	b := &Bindings{
		Operands: map[string]Operand{
			"A":    {Kind: "token", Rule: `p.Tok(p.Kind("A"))`, Pattern: `p.Kind("A")`},
			"B":    {Kind: "token", Rule: `p.Tok(p.Kind("B"))`, Pattern: `p.Kind("B")`},
			"C":    {Kind: "token", Rule: `p.Tok(p.Kind("C"))`, Pattern: `p.Kind("C")`},
			"Semi": {Kind: "token", Rule: `p.Tok(p.Kind("Semi"))`, Pattern: `p.Kind("Semi")`},
			"NL":   {Kind: "token", Rule: `p.Tok(p.Kind("NL"))`, Pattern: `p.Kind("NL")`},
		},
		DefaultRules: &DefaultRules{
			ChoicePolicy:       "first",
			UnboundedLookahead: true,
		},
	}
	code := emit(t, compile(t, gramPath, "", b), Options{Package: "pegroll", Bindings: b})
	src := string(code)
	for _, want := range []string{
		"p.Opt(p.Choose(p.ChoiceSpec{Policy: p.First, Lookahead: math.MaxInt},",
		"p.Many(p.Choose(p.ChoiceSpec{Policy: p.First, Lookahead: math.MaxInt},",
		"p.Choose(p.ChoiceSpec{Policy: p.First, Lookahead: math.MaxInt},",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("missing expected rollback emission %q:\n%s", want, src)
		}
	}

	runGenerated(t, map[string]string{
		"gen.go": src,
		"gen_test.go": `package pegroll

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

func runRule(t *testing.T, rule p.Rule, kinds ...string) error {
	t.Helper()
	toks := make([]p.Token, len(kinds))
	for i, k := range kinds {
		toks[i] = p.Token{Kind: p.TokenKind(k), Text: k}
	}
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

func mustFullParse(t *testing.T, name string, rule p.Rule, kinds ...string) {
	t.Helper()
	if err := runRule(t, rule, kinds...); err != nil {
		t.Fatalf("%s (%v): expected full parse, got err=%v", name, kinds, err)
	}
}

func TestUnboundedLookaheadRuntime(t *testing.T) {
	// (a) Variable-length shared prefix rollback across choice arms
	mustFullParse(t, "SharedPrefix-arm1", ProsaSharedPrefix(), "A", "A", "A", "B")
	mustFullParse(t, "SharedPrefix-arm2", ProsaSharedPrefix(), "A", "A", "A", "C")

	// (b) Partially consumed optional rollback
	mustFullParse(t, "OptRollback-a", ProsaOptRollback(), "A")
	mustFullParse(t, "OptRollback-aba", ProsaOptRollback(), "A", "B", "A")

	// (c) Partially consumed final repetition rollback (* and +)
	mustFullParse(t, "ManyRollback-a", ProsaManyRollback(), "A")
	mustFullParse(t, "ManyRollback-aba", ProsaManyRollback(), "A", "B", "A")
	mustFullParse(t, "ManyRollback-ababa", ProsaManyRollback(), "A", "B", "A", "B", "A")
	mustFullParse(t, "PlusRollback-aba", ProsaPlusRollback(), "A", "B", "A")
	mustFullParse(t, "PlusRollback-ababa", ProsaPlusRollback(), "A", "B", "A", "B", "A")

	// (d) Gather followed by optional trailing delimiter
	mustFullParse(t, "Gather-a-nl", ProsaGatherTrail(), "A", "NL")
	mustFullParse(t, "Gather-a-semi-a-nl", ProsaGatherTrail(), "A", "Semi", "A", "NL")
	mustFullParse(t, "Gather-a-semi-a-semi-nl", ProsaGatherTrail(), "A", "Semi", "A", "Semi", "NL")
	mustFullParse(t, "Gather-a-semi-nl", ProsaGatherTrail(), "A", "Semi", "NL")

	// (e) Policy: p.First — locally succeeding earlier arm wins over later longer arm.
	// On input ["A", "B"], FirstWins matches only "A", so requiring trailing EOF fails.
	if err := runRule(t, ProsaFirstWins(), "A", "B"); err == nil {
		t.Fatalf("FirstWins on [A, B]: expected failure because p.First commits first arm A leaving B unconsumed")
	}
	// Whereas matching FirstWins followed by B succeeds because FirstWins consumed only A!
	mustFullParse(t, "FirstWins-A-then-B", p.Seq(ProsaFirstWins(), p.Tok(p.Kind("B"))), "A", "B")
}
`,
	})
}
