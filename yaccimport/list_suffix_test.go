package yaccimport

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xiam/prosa/yaccimport/internal/testutil"
)

func verifyListSuffixRuntime(
	t *testing.T,
	yaccSrc string,
	root string,
	accept [][]string,
	reject [][]string,
) ConvertResult {
	t.Helper()
	g, err := Parse(yaccSrc)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	res, err := Convert(g, ConvertOptions{
		Roots:        []string{root},
		ChoicePolicy: "longest",
	})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable=true, got report: %+v", res.Report)
	}
	bJSON, err := GenerateTokenBindings(res.Report.ExternalTokens)
	if err != nil {
		t.Fatal(err)
	}

	var tb strings.Builder
	fmt.Fprintf(&tb, `package listsuffixtest

import (
	"fmt"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type node struct {
	env  tree.Envelope
	kids []*node
}

func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.kids) {
		return nil, false
	}
	return n.kids[i], true
}

type tokSrc struct {
	toks []p.Token
}

func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*tokSrc) DiscardBefore(int)                {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func TestFullInputRecognition(t *testing.T) {
	g := p.Grammar{
		Start: %q,
		Rules: map[string]p.Rule{
			%q: Prosa%s(),
		},
	}
	if err := ProsaRegisterRules(g.Rules); err != nil {
		t.Fatal(err)
	}
	eng, err := p.Configure(g, p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) {
			var kids []*node
			for _, f := range b.Fields {
				kids = append(kids, f.Nodes...)
			}
			sp := b.Span
			hasSpan := false
			extend := func(c tree.Span) {
				if c.End <= c.Start {
					return
				}
				if !hasSpan {
					sp = c
					hasSpan = true
					return
				}
				if c.Start < sp.Start {
					sp.Start = c.Start
				}
				if c.End > sp.End {
					sp.End = c.End
				}
			}
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				extend(tk.Span)
			}
			for _, k := range kids {
				extend(k.env.Span)
			}
			return &node{env: tree.NewEnvelope(b.Kind, sp), kids: kids}, nil
		},
		File: func(sp tree.Span, kids []*node, _ []p.Trivia) (*node, error) {
			return &node{env: tree.NewEnvelope("$file", sp), kids: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*node, error) {
			return nil, fmt.Errorf("syntax error: %%v", prob)
		},
	}, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	parseFull := func(kinds []string) bool {
		toks := make([]p.Token, len(kinds))
		for i, k := range kinds {
			toks[i] = p.Token{Kind: p.TokenKind(k), Text: k, Span: tree.Span{Source: "test", Start: i, End: i + 1}}
		}
		rootNode, status, runErr := eng.Start(&tokSrc{toks: toks}, "").Run()
		if runErr != nil || status != p.Done || rootNode == nil {
			return false
		}
		sp := rootNode.Info().Span
		if len(rootNode.kids) == 1 {
			sp = rootNode.kids[0].Info().Span
		}
		return sp.End == len(toks)
	}
`, root, root, root)
	for _, seq := range accept {
		fmt.Fprintf(&tb, "\tif !parseFull(%#v) { t.Fatalf(\"rejected valid full input %%v\", %#v) }\n", seq, seq)
	}
	for _, seq := range reject {
		fmt.Fprintf(&tb, "\tif parseFull(%#v) { t.Fatalf(\"accepted invalid input %%v\", %#v) }\n", seq, seq)
	}
	tb.WriteString("}\n")

	testutil.RunGeneratedGoTest(t, "listsuffixtest", res.Prosa, root, bJSON, tb.String())
	return res
}

func TestListOverlappingSuffixLowering(t *testing.T) {
	t.Run("shape1a-nullable-safe-gamma-and-shared-dedup", func(t *testing.T) {
		const ySrc = `%token ID KEY FOO BAR
%%
top:
    FOO '(' list opt_clause ')'
    | BAR '(' list opt_clause ')'
    ;
list:
    elem
    | list ',' elem
    ;
opt_clause:
    ',' KEY elem
    | %empty
    ;
elem:
    ID
    | KEY
    ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"FOO", "(", "ID", ")"},
				{"FOO", "(", "ID", ",", "ID", ")"},
				{"FOO", "(", "ID", ",", "KEY", ")"},
				{"FOO", "(", "ID", ",", "KEY", "ID", ")"},
				{"FOO", "(", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"FOO", "(", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
				{"FOO", "(", "ID", ",", "KEY", "KEY", ")"},
				{"FOO", "(", "ID", ",", "KEY", ",", "ID", ")"},
				{"BAR", "(", "ID", ",", "KEY", "ID", ")"},
				{"BAR", "(", "ID", ",", "KEY", ")"},
			},
			[][]string{
				{"FOO", "(", "ID", ",", "KEY", "ID", ",", "ID", ")"},
				{"FOO", "(", "KEY", "ID", ")"},
				{"BAR", "(", "ID", ",", "KEY", "ID", ",", "ID", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__with_opt_clause =") {
			t.Fatalf("expected shared list__with_opt_clause helper:\n%s", res.Prosa)
		}
		if strings.Contains(res.Prosa, "list__with_opt_clause_2") {
			t.Fatalf("expected two safe callers to share one helper:\n%s", res.Prosa)
		}
		if strings.Count(res.Prosa, "list__with_opt_clause ") < 2 && strings.Count(res.Prosa, "list__with_opt_clause \"") < 2 {
			// Verify both FOO and BAR arms reference the shared helper.
			if strings.Count(res.Prosa, "list__with_opt_clause") < 3 {
				t.Fatalf("expected both callers to reference shared list__with_opt_clause:\n%s", res.Prosa)
			}
		}
	})

	t.Run("shape1a-nonnullable-safe-gamma", func(t *testing.T) {
		const ySrc = `%token ID KEY
%%
top: '(' list req_clause ')' ;
list: elem | list ',' elem ;
req_clause: ',' KEY elem ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "KEY", "KEY", ")"},
			},
			[][]string{
				{"(", "ID", ")"},
				{"(", "ID", ",", "KEY", ")"},
				{"(", "ID", ",", "KEY", "ID", ",", "ID", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__with_req_clause =") {
			t.Fatalf("expected list__with_req_clause helper:\n%s", res.Prosa)
		}
	})

	t.Run("shape1b-caller-continuation-folding-and-context-isolation", func(t *testing.T) {
		const ySrc = `%token ID KEY END
%left END
%left KEY
%%
top:
    '(' list suffix END ')'
    | '[' list suffix END ']'
    ;
list: elem | list ',' elem ;
suffix: ',' KEY END | %empty ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", "END", ")"},
				{"(", "ID", ",", "KEY", "END", ")"},
				{"(", "ID", ",", "KEY", "END", "END", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "END", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "END", "END", ")"},
				{"[", "ID", ",", "KEY", "END", "]"},
				{"[", "ID", ",", "KEY", "END", "END", "]"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", "END", "END", "END", ")"},
				{"(", "ID", ",", "KEY", "END", "]"},
				{"[", "ID", ",", "KEY", "END", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__with_suffix__ctx =") || !strings.Contains(res.Prosa, "node list__with_suffix__ctx_2 =") {
			t.Fatalf("expected two distinct context-bound helpers for END ')' vs END ']':\n%s", res.Prosa)
		}
	})

	t.Run("shape1c-conservative-decline-empty-gamma-overlapping-follow", func(t *testing.T) {
		const ySrc = `%token ID KEY END
%left END
%left KEY
%%
top: '(' sub END ')' ;
sub: list suffix ;
list: elem | list ',' elem ;
suffix: ',' KEY END | %empty ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", "END", ")"},
				{"(", "ID", ",", "KEY", "END", ")"},
			},
			[][]string{
				{"(", "ID", ")"},
			},
		)
		if strings.Contains(res.Prosa, "list__with_suffix") {
			t.Fatalf("expected Shape 1c conservative decline for sub with overlapping FOLLOW(sub):\n%s", res.Prosa)
		}
	})

	t.Run("outer-follow-decline-shape2", func(t *testing.T) {
		const ySrc = `%token ID KEY MARK END
%%
top: '(' sub END ')' ;
sub: list ',' KEY val ;
val: MARK ',' KEY ID END | ID ;
list: elem | list ',' elem ;
elem: ID | KEY MARK ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "KEY", "MARK", ",", "KEY", "ID", "END", ")"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
			},
		)
		if strings.Contains(res.Prosa, "list__with_") {
			t.Fatalf("expected Shape 2 outer-FOLLOW(sub) conservative decline:\n%s", res.Prosa)
		}
	})

	t.Run("outer-follow-decline-case1b", func(t *testing.T) {
		const ySrc = `%token ID KEY MARK END
%%
top: '(' sub END ')' ;
sub: list suffix gamma ;
suffix: ',' KEY MARK | ',' KEY ;
gamma: MARK ',' KEY ID END | ID ;
list: elem | list ',' elem ;
elem: ID | KEY MARK ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "KEY", "MARK", ",", "KEY", "ID", "END", ")"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
			},
		)
		if strings.Contains(res.Prosa, "list__with_") {
			t.Fatalf("expected Case 1b outer-FOLLOW(sub) conservative decline:\n%s", res.Prosa)
		}
	})

	t.Run("outer-follow-decline-case1a-single-symbol-clause-head", func(t *testing.T) {
		const ySrc = `%token ID KEY MARK END
%%
top: '(' sub END ')' ;
sub: list suffix ;
list: elem | list ',' elem ;
elem: ID | KEY MARK ;
suffix: ',' KEY ID | long_clause ;
long_clause: ',' KEY MARK ',' KEY ID END ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "KEY", "MARK", ",", "KEY", "ID", "END", ")"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
			},
		)
		if strings.Contains(res.Prosa, "list__with_") {
			t.Fatalf("expected Case 1a single-symbol clause-head outer-FOLLOW(sub) conservative decline:\n%s", res.Prosa)
		}
	})

	t.Run("shape2-inline-suffix", func(t *testing.T) {
		const ySrc = `%token ID KEY
%%
top: '(' list ',' KEY elem ')' ;
list: elem | list ',' elem ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "KEY", "KEY", ")"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", ")"},
				{"(", "ID", ",", "KEY", "ID", ",", "ID", ")"},
				{"(", "ID", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__with_suffix =") {
			t.Fatalf("expected list__with_suffix helper:\n%s", res.Prosa)
		}
	})

	t.Run("mixed-own-tail-and-inline-suffix", func(t *testing.T) {
		const ySrc = `%token ID KEY
%%
top: '(' list ',' elem ',' KEY elem ')' ;
list: elem | list ',' elem ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
			},
			[][]string{
				{"(", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ",", "ID", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__plus_with_suffix =") {
			t.Fatalf("expected list__plus_with_suffix helper:\n%s", res.Prosa)
		}
	})

	t.Run("mixed-own-tail-and-nullable-clause", func(t *testing.T) {
		const ySrc = `%token ID KEY
%%
top: '(' list ',' elem opt_clause ')' ;
list: elem | list ',' elem ;
opt_clause: ',' KEY elem | %empty ;
elem: ID | KEY ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "ID", ")"},
				{"(", "ID", ",", "KEY", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "ID", ")"},
				{"(", "ID", ",", "KEY", ",", "KEY", "ID", ")"},
			},
			[][]string{
				{"(", "ID", ")"},
				{"(", "ID", ",", "KEY", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "KEY", "ID", ",", "ID", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__plus_with_opt_clause =") {
			t.Fatalf("expected list__plus_with_opt_clause helper:\n%s", res.Prosa)
		}
	})

	t.Run("shape1-preserves-nested-own-tail-inside-inlined-clause", func(t *testing.T) {
		const ySrc = `%token ID KEY VAL
%%
top: '(' list opt_clause ')' ;
list: elem | list ',' elem ;
elem: ID | KEY ;
opt_clause: ',' KEY | ';' items ',' val | %empty ;
items: val | items ',' val ;
val: VAL ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ")"},
				{"(", "ID", ",", "KEY", ")"},
				{"(", "ID", ";", "VAL", ",", "VAL", ")"},
				{"(", "ID", ",", "ID", ";", "VAL", ",", "VAL", ",", "VAL", ")"},
			},
			[][]string{
				{"(", "ID", ";", "VAL", ")"},
				{"(", "ID", ";", "VAL", ",", ")"},
			},
		)
		if !strings.Contains(res.Prosa, "node list__with_opt_clause =") {
			t.Fatalf("expected list__with_opt_clause helper:\n%s", res.Prosa)
		}
		if !strings.Contains(res.Prosa, `";" items__plus`) {
			t.Fatalf("expected nested own-tail rewrite items__plus to be preserved inside list__with_opt_clause__tail:\n%s", res.Prosa)
		}
	})

	t.Run("nested-suffix-preserves-outer-own-tail", func(t *testing.T) {
		const ySrc = `%token BASE ID KEY MARK VAL
%%
top: '(' outer sep inner ',' KEY VAL ')' ;
outer: BASE | outer sep inner ',' KEY VAL ;
sep: ';' ;
inner: sub | inner ',' sub ;
sub: ID | KEY MARK ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "BASE", ";", "ID", ",", "KEY", "VAL", ")"},
				{"(", "BASE", ";", "ID", ",", "KEY", "VAL", ";", "ID", ",", "KEY", "MARK", ",", "KEY", "VAL", ")"},
			},
			[][]string{
				{"(", "BASE", ")"},
				{"(", "BASE", ";", "ID", ",", "KEY", ")"},
			},
		)
		if !strings.Contains(res.Prosa, `node top = "(" outer__plus ")"`) {
			t.Fatalf("expected outer__plus preserved in top:\n%s", res.Prosa)
		}
		if !strings.Contains(res.Prosa, "node inner__with_suffix =") {
			t.Fatalf("expected inner__with_suffix helper inside outer tail:\n%s", res.Prosa)
		}
	})

	t.Run("non-overlapping-reserved-control-not-rewritten", func(t *testing.T) {
		const ySrc = `%token ID RESERVED
%%
top: '(' list ',' RESERVED elem ')' ;
list: elem | list ',' elem ;
elem: ID ;
%%
`
		res := verifyListSuffixRuntime(t, ySrc, "top",
			[][]string{
				{"(", "ID", ",", "RESERVED", "ID", ")"},
				{"(", "ID", ",", "ID", ",", "RESERVED", "ID", ")"},
			},
			[][]string{
				{"(", "ID", ")"},
				{"(", "ID", ",", "RESERVED", ")"},
			},
		)
		if strings.Contains(res.Prosa, "list__with_") {
			t.Fatalf("non-overlapping RESERVED continuation should not emit list__with_* helper:\n%s", res.Prosa)
		}
	})

	t.Run("choice-policy-first-does-not-fire", func(t *testing.T) {
		const ySrc = `%token ID KEY
%%
top: '(' list opt_clause ')' ;
list: elem | list ',' elem ;
opt_clause: ',' KEY elem | %empty ;
elem: ID | KEY ;
%%
`
		g, err := Parse(ySrc)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Convert(g, ConvertOptions{
			Roots:        []string{"top"},
			ChoicePolicy: "first",
			ReportOnly:   true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Prosa, "list__with_") {
			t.Fatalf("choicePolicy=first should not rewrite list__with_*:\n%s", res.Prosa)
		}
		// Under first-choice, list's ',' overlap remains reported in greedyOverlaps.
		foundListOverlap := false
		for _, ov := range res.Report.GreedyOverlaps {
			if ov.Rule == "list" && ov.Kind == "list" {
				foundListOverlap = true
			}
		}
		if !foundListOverlap {
			t.Fatalf("expected choicePolicy=first to retain list greedyOverlap, got %+v", res.Report.GreedyOverlaps)
		}
	})
}
