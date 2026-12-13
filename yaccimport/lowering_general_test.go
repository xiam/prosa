package yaccimport

import (
	"slices"
	"testing"
)

func TestPureListPrecAndCallerGuardSoundness(t *testing.T) {
	// 1. Positive control: MySQL-style bool_pri with closed trailing symbols
	// (`bool_pri IS NULL_SYM %prec IS`), unannotated `comp_op predicate`, and
	// lower-prec base & caller (`%prec SET_VAR` < `IS`/`EQ`).
	posSrc := `
%left SET_VAR
%left EQ IS
%token ID NULL_SYM ALL ANY_SYM LPAREN RPAREN
%%
expr:
    bool_pri IS ID %prec IS
  | bool_pri %prec SET_VAR
  ;
bool_pri:
    bool_pri IS NULL_SYM %prec IS
  | bool_pri comp_op predicate
  | bool_pri comp_op all_or_any table_subquery %prec EQ
  | predicate %prec SET_VAR
  ;
comp_op: EQ ;
all_or_any: ALL | ANY_SYM ;
table_subquery: LPAREN expr RPAREN ;
predicate: ID ;
`
	gPos, err := Parse(posSrc)
	if err != nil {
		t.Fatal(err)
	}
	resPos, err := Convert(gPos, ConvertOptions{Roots: []string{"expr"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("expected valid MySQL-style bool_pri to compile, got error: %v", err)
	}
	if !resPos.Report.Compilable {
		t.Fatalf("expected compilable=true, got report: %+v", resPos.Report)
	}
	if !slices.Contains(resPos.Report.DesugaredLists, "bool_pri") {
		t.Fatalf("expected bool_pri in DesugaredLists, got %v", resPos.Report.DesugaredLists)
	}

	// Verify generated runtime parses chained bool_pri forms cleanly.
	runGeneratedGoTest(t, "boolpriguard", resPos.Prosa, "expr_rule", resPos.Report.ExternalTokens, `package boolpriguard

import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	env      tree.Envelope
	tokens   []p.Token
	children []*astNode
}
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.children) { return nil, false }
	return n.children[i], true
}
type tokSrc struct { toks []p.Token; endByte int }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "sql", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	for _, tok := range s.toks {
		if tok.Span.Start >= m.Byte {
			return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: tok.Span.End}}, nil
		}
	}
	return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: s.endByte}}, nil
}
func lex(in string) []p.Token {
	var out []p.Token
	pos := 0
	for _, w := range strings.Fields(in) {
		k := "ID"
		switch w {
		case "IS": k = "IS"
		case "NULL": k = "NULL_SYM"
		case "=": k = "EQ"
		case "ALL": k = "ALL"
		case "ANY": k = "ANY_SYM"
		case "(": k = "LPAREN"
		case ")": k = "RPAREN"
		}
		out = append(out, p.Token{Kind: p.TokenKind(k), Text: w, Span: tree.Span{Source: "sql", Start: pos, End: pos + len(w)}})
		pos += len(w) + 1
	}
	return out
}
func TestBoolPriRuntime(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var toks []p.Token
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				toks = append(toks, tk)
			}
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), tokens: toks, children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) {
			return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("syntax error: %v", prob) },
	}
	g := p.Grammar{Start: "expr_rule", Rules: map[string]p.Rule{"expr_rule": Prosaexpr_rule()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	for _, q := range []string{
		"a IS NULL",
		"a = b",
		"a = b IS NULL",
		"a = ANY ( b )",
		"a = b IS true",
	} {
		toks := lex(q)
		end := toks[len(toks)-1].Span.End
		res, status, err := engine.Start(&tokSrc{toks: toks, endByte: end}, "").Run()
		if err != nil || status != p.Done || res == nil || res.Info().Span.End != end {
			t.Fatalf("query %q failed: err=%v status=%v res=%v", q, err, status, res)
		}
	}
}
`)

	// 2. Negative tests asserting deliberate refusal (nonListLeftRecursive).
	negCases := []struct {
		name      string
		root      string
		wantInDLR string
		src       string
	}{
		{
			name:      "trailing-continuation recursive arm (p: A | p 'x' y %prec HIGH; y: Y | y 'x' Y Z)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left 'x'
%left HIGH
%token A Y Z
%%
input: p ';' ;
p: A | p 'x' y %prec HIGH ;
y: Y | y 'x' Y Z ;
`,
		},
		{
			name:      "continuing base arm with equal %left precedence",
			root:      "input",
			wantInDLR: "p",
			src: `
%left 'x'
%token Y Z
%%
input: p ';' ;
p: y %prec 'x' | p 'x' Y ;
y: Y | y 'x' Y Z ;
`,
		},
		{
			name:      "continuing base arm with %nonassoc precedence",
			root:      "input",
			wantInDLR: "p",
			src: `
%nonassoc 'x'
%token Y Z
%%
input: p ';' ;
p: y %prec 'x' | p 'x' Y ;
y: Y | y 'x' Y Z ;
`,
		},
		{
			name:      "competing caller wrapper: p %prec HIGH (with %prec on p)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left LOW
%left 'x'
%left HIGH
%token ID
%%
input: wrapper 'x' | 'b' p ;
wrapper: p %prec HIGH ;
p: ID %prec LOW | p 'x' %prec HIGH ;
`,
		},
		{
			name:      "competing caller wrapper: p %prec HIGH (without %prec on p)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left LOW
%left 'x'
%left HIGH
%token ID
%%
input: wrapper 'x' | 'b' p ;
wrapper: p %prec HIGH ;
p: ID | p 'x' ;
`,
		},
		{
			name:      "Case (A): nullable suffix empty rule competing via FOLLOW(q)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left LOW
%left 'x'
%left HIGH
%token ID
%%
input: q 'x' | 'b' p ;
q: p opt_z ;
opt_z: %empty %prec HIGH | 'z' ;
p: ID %prec LOW | p 'x' %prec HIGH ;
`,
		},
		{
			name:      "Case (B): non-nullable suffix empty rule competing via FIRST('x')",
			root:      "input",
			wantInDLR: "p",
			src: `
%left LOW
%left 'x'
%left HIGH
%token ID
%%
input: q | 'b' p ;
q: p opt_z 'x' ;
opt_z: %empty %prec HIGH | 'z' ;
p: ID %prec LOW | p 'x' %prec HIGH ;
`,
		},
		{
			name:      "Case (C): nested empty rule lookahead from enclosing rule r",
			root:      "input",
			wantInDLR: "lst",
			src: `
%left LOW
%left 'x'
%left HIGH
%token ID
%%
input: q | 'b' lst ;
q: lst r ;
r: opt_z 'x' ;
opt_z: %empty %prec HIGH | 'z' ;
lst: ID %prec LOW | lst 'x' %prec HIGH ;
`,
		},
		{
			name:      "operator-lowered competing caller (guard must run on original grammar)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left LOW
%left '+'
%left 'x'
%left HIGH
%token ID
%%
input: expr 'x' | 'b' p ;
expr: expr '+' expr | p %prec HIGH ;
p: ID %prec LOW | p 'x' %prec HIGH ;
`,
		},
		{
			name:      "trailing continuation competing against FOLLOW(p) (p: A | p X e %prec HIGH; input: p PLUS e)",
			root:      "input",
			wantInDLR: "p",
			src: `
%left PLUS
%left HIGH
%token A B X
%%
input: p PLUS e ;
p: A | p X e %prec HIGH ;
e: B | e PLUS e ;
`,
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			res, err := Convert(g, ConvertOptions{
				Roots:        []string{tc.root},
				ChoicePolicy: "longest",
				ReportOnly:   true,
			})
			if err != nil {
				t.Fatalf("Convert(ReportOnly) failed: %v", err)
			}
			if res.Report.Compilable {
				t.Fatalf("expected compilable=false (deliberate refusal of %q), got compilable=true; desugaredLists=%v", tc.wantInDLR, res.Report.DesugaredLists)
			}
			if !slices.Contains(res.Report.NonListLeftRecursive, tc.wantInDLR) {
				t.Fatalf("expected %q in NonListLeftRecursive, got %v", tc.wantInDLR, res.Report.NonListLeftRecursive)
			}
		})
	}
}

func TestSplitPrecPostfixLoweringAndNegativeGuards(t *testing.T) {
	// Positive: MySQL-style simple_expr where COLLATE_SYM (level 20) carries %prec NEG (level 18).
	posSrc := `
%left OR_OR_SYM
%left NEG '~'
%right BINARY_SYM COLLATE_SYM
%token ID
%%
simple_expr:
    ID
  | simple_expr OR_OR_SYM simple_expr
  | '-' simple_expr %prec NEG
  | '+' simple_expr %prec NEG
  | '~' simple_expr %prec NEG
  | not2 simple_expr %prec NEG
  | BINARY_SYM simple_expr %prec NEG
  | simple_expr COLLATE_SYM ident %prec NEG
  | '(' simple_expr ')'
  ;
not2: '!' ;
ident: ID ;
`
	g, err := Parse(posSrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"simple_expr"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("expected simple_expr split-prec postfix to compile: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable=true, got %+v", res.Report)
	}

	runGeneratedGoTest(t, "splitpost", res.Prosa, "simple_expr", res.Report.ExternalTokens, `package splitpost

import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	env      tree.Envelope
	tokens   []p.Token
	children []*astNode
}
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.children) { return nil, false }
	return n.children[i], true
}
type tokSrc struct { toks []p.Token; endByte int }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "sql", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	for _, tok := range s.toks {
		if tok.Span.Start >= m.Byte {
			return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: tok.Span.End}}, nil
		}
	}
	return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: s.endByte}}, nil
}
func lex(in string) []p.Token {
	var out []p.Token
	pos := 0
	for _, w := range strings.Fields(in) {
		k := "ID"
		switch w {
		case "||": k = "OR_OR_SYM"
		case "COLLATE": k = "COLLATE_SYM"
		case "BINARY": k = "BINARY_SYM"
		case "-", "+", "~", "!", "(", ")": k = w
		}
		out = append(out, p.Token{Kind: p.TokenKind(k), Text: w, Span: tree.Span{Source: "sql", Start: pos, End: pos + len(w)}})
		pos += len(w) + 1
	}
	return out
}
func fold(n *astNode) string {
	k := string(n.env.Kind)
	switch {
	case strings.Contains(k, "_Postfix_"):
		return fmt.Sprintf("Collate(%s, %s)", fold(n.children[0]), collectText(n.children[1]))
	case k == "simple_expr__op_prefix":
		return fmt.Sprintf("Neg(%s)", fold(n.children[0]))
	case k == "simple_expr" || strings.HasPrefix(k, "simple_expr__tier_"):
		// Level 17 OR_OR_SYM infix chain: base (OR_OR_SYM rhs)*
		if len(n.children) == 1 {
			return fold(n.children[0])
		}
		acc := fold(n.children[0])
		for _, tail := range n.children[1:] {
			acc = fmt.Sprintf("OrOr(%s, %s)", acc, fold(tail))
		}
		return acc
	}
	if len(n.children) == 0 {
		return collectText(n)
	}
	if len(n.children) == 1 {
		return fold(n.children[0])
	}
	parts := make([]string, len(n.children))
	for i, c := range n.children { parts[i] = fold(c) }
	return fmt.Sprintf("%s(%s)", k, strings.Join(parts, ", "))
}
func collectText(n *astNode) string {
	var parts []string
	for _, tok := range n.tokens { parts = append(parts, tok.Text) }
	for _, c := range n.children {
		if s := collectText(c); s != "" { parts = append(parts, s) }
	}
	return strings.Join(parts, " ")
}
func TestSplitPrecPostfixGrouping(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var toks []p.Token
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				toks = append(toks, tk)
			}
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), tokens: toks, children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) {
			return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("syntax error: %v", prob) },
	}
	g := p.Grammar{Start: "simple_expr", Rules: map[string]p.Rule{"simple_expr": Prosasimple_expr()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	cases := []struct{ in, want string }{
		{"- a COLLATE c", "Neg(Collate(a, c))"},
		{"a || b COLLATE c", "OrOr(a, Collate(b, c))"},
		{"a COLLATE c1 COLLATE c2", "Collate(Collate(a, c1), c2)"},
	}
	for _, tc := range cases {
		toks := lex(tc.in)
		end := toks[len(toks)-1].Span.End
		res, status, err := engine.Start(&tokSrc{toks: toks, endByte: end}, "").Run()
		if err != nil || status != p.Done || res == nil || res.Info().Span.End != end {
			t.Fatalf("%q parse failed: err=%v status=%v", tc.in, err, status)
		}
		got := fold(res.children[0])
		if got != tc.want {
			t.Fatalf("%q grouping: got %q, want %q", tc.in, got, tc.want)
		}
	}
}
`)

	// Negative 1: prefix-conflicting split postfix (P 'a' %prec LOW vs P 'a' 'b' %prec HIGH)
	// inside an operator-precedence production (with infix '+').
	negPrefixConflict := `
%left LOW
%left '+'
%left 'a' 'b'
%left HIGH
%token ID
%%
p:
    ID
  | p '+' p
  | p 'a' %prec LOW
  | p 'a' 'b' %prec HIGH
  ;
`
	gNeg1, err := Parse(negPrefixConflict)
	if err != nil {
		t.Fatal(err)
	}
	resNeg1, err := Convert(gNeg1, ConvertOptions{Roots: []string{"p"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if resNeg1.Report.Compilable || !slices.Contains(resNeg1.Report.NonListLeftRecursive, "p") {
		t.Fatalf("expected prefix-conflicting split postfix to be refused, got %+v", resNeg1.Report)
	}

	// Negative 2: split postfix whose trailing symbol can continue on an operator of P.
	negCont := `
%left '+'
%left '@'
%left HIGH
%token ID Y
%%
p:
    ID
  | p '+' p
  | p '@' y %prec HIGH
  ;
y: Y | y '+' Y ;
`
	gNeg2, err := Parse(negCont)
	if err != nil {
		t.Fatal(err)
	}
	resNeg2, err := Convert(gNeg2, ConvertOptions{Roots: []string{"p"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if resNeg2.Report.Compilable || !slices.Contains(resNeg2.Report.NonListLeftRecursive, "p") {
		t.Fatalf("expected split postfix with continuing trailing symbol to be refused, got %+v", resNeg2.Report)
	}

	// Negative 3: split postfix whose trailing symbol can continue on FOLLOW(s)
	// where the arm's reduction precedence NEG beats FOLLOW token PLUS.
	negFollow := `
%left PLUS
%left NEG
%left COLLATE
%token A B MINUS
%%
input: s PLUS e ;
s:
    A
  | MINUS s %prec NEG
  | s COLLATE e %prec NEG
  ;
e: B | e PLUS e ;
`
	gNeg3, err := Parse(negFollow)
	if err != nil {
		t.Fatal(err)
	}
	resNeg3, err := Convert(gNeg3, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if resNeg3.Report.Compilable || !slices.Contains(resNeg3.Report.NonListLeftRecursive, "s") {
		t.Fatalf("expected split postfix with FOLLOW(s) reduction conflict to be refused, got %+v", resNeg3.Report)
	}
}

func TestMixedJoinSCCLoweringAndSoundness(t *testing.T) {
	// Reduced MySQL 8.4.0 joined_table <-> table_reference grammar.
	joinSrc := `
%left CONDITIONLESS_JOIN
%left JOIN_SYM INNER_SYM CROSS STRAIGHT_JOIN NATURAL LEFT RIGHT ON_SYM USING
%token ID
%%
table_reference:
    table_factor
  | joined_table
  ;
table_factor:
    ID
  | '(' table_reference ')'
  ;
joined_table:
    table_reference inner_join_type table_reference ON_SYM ID
  | table_reference inner_join_type table_reference USING '(' ID ')'
  | table_reference outer_join_type table_reference ON_SYM ID
  | table_reference outer_join_type table_reference USING '(' ID ')'
  | table_reference inner_join_type table_reference %prec CONDITIONLESS_JOIN
  | table_reference natural_join_type table_factor
  ;
inner_join_type:
    JOIN_SYM
  | INNER_SYM JOIN_SYM
  | CROSS JOIN_SYM
  | STRAIGHT_JOIN
  ;
outer_join_type:
    LEFT JOIN_SYM
  | RIGHT JOIN_SYM
  ;
natural_join_type:
    NATURAL JOIN_SYM
  ;
`
	g, err := Parse(joinSrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"table_reference"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("expected mixed MySQL join SCC to compile: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.IndirectLeftRecursive) != 0 {
		t.Fatalf("expected compilable=true with zero cycles, got %+v", res.Report)
	}

	runGeneratedGoTest(t, "mixedjoin", res.Prosa, "table_reference", res.Report.ExternalTokens, `package mixedjoin

import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	env      tree.Envelope
	tokens   []p.Token
	children []*astNode
}
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.children) { return nil, false }
	return n.children[i], true
}
type tokSrc struct { toks []p.Token; endByte int }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "sql", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	for _, tok := range s.toks {
		if tok.Span.Start >= m.Byte {
			return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: tok.Span.End}}, nil
		}
	}
	return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: s.endByte}}, nil
}
func lex(in string) []p.Token {
	var out []p.Token
	pos := 0
	for _, w := range strings.Fields(in) {
		k := "ID"
		switch w {
		case "JOIN": k = "JOIN_SYM"
		case "INNER": k = "INNER_SYM"
		case "CROSS": k = "CROSS"
		case "STRAIGHT_JOIN": k = "STRAIGHT_JOIN"
		case "NATURAL": k = "NATURAL"
		case "LEFT": k = "LEFT"
		case "RIGHT": k = "RIGHT"
		case "ON": k = "ON_SYM"
		case "USING": k = "USING"
		case "(", ")": k = w
		}
		out = append(out, p.Token{Kind: p.TokenKind(k), Text: w, Span: tree.Span{Source: "sql", Start: pos, End: pos + len(w)}})
		pos += len(w) + 1
	}
	return out
}
func textOf(n *astNode) string {
	var parts []string
	for _, tok := range n.tokens { parts = append(parts, tok.Text) }
	for _, c := range n.children {
		if s := textOf(c); s != "" { parts = append(parts, s) }
	}
	return strings.Join(parts, " ")
}
func collectTailSteps(seq *astNode) []*astNode {
	var out []*astNode
	for _, c := range seq.children {
		switch string(c.env.Kind) {
		case "table_reference__join_tail":
			out = append(out, c)
		case "table_reference__join_seq":
			out = append(out, collectTailSteps(c)...)
		}
	}
	return out
}
func foldJoin(n *astNode) string {
	k := string(n.env.Kind)
	switch k {
	case "table_reference":
		// outer__qual inner_join_type table_reference | outer__qual
		if len(n.children) == 1 {
			return foldJoin(n.children[0])
		}
		return fmt.Sprintf("(%s %s %s)", foldJoin(n.children[0]), textOf(n.children[1]), foldJoin(n.children[2]))
	case "table_reference__qual":
		if len(n.children) == 1 {
			return foldJoin(n.children[0])
		}
		acc := foldJoin(n.children[0])
		for _, step := range collectTailSteps(n.children[1]) {
			op := textOf(step.children[0])
			if len(step.children) == 2 {
				hasON := false
				hasUSING := false
				for _, tok := range step.tokens {
					if tok.Kind == "ON_SYM" { hasON = true }
					if tok.Kind == "USING" { hasUSING = true }
				}
				rhs := foldJoin(step.children[1])
				if hasON {
					qual := ""
					for _, tok := range step.tokens {
						if tok.Kind == "ID" { qual = tok.Text }
					}
					acc = fmt.Sprintf("(%s %s %s ON %s)", acc, op, rhs, qual)
				} else if hasUSING {
					qual := ""
					for _, tok := range step.tokens {
						if tok.Kind == "ID" { qual = tok.Text }
					}
					acc = fmt.Sprintf("(%s %s %s USING %s)", acc, op, rhs, qual)
				} else {
					acc = fmt.Sprintf("(%s %s %s)", acc, op, rhs)
				}
			}
		}
		return acc
	case "table_reference__atom":
		return foldJoin(n.children[0])
	case "table_factor":
		if len(n.children) == 1 {
			return foldJoin(n.children[0])
		}
		return textOf(n)
	}
	return textOf(n)
}
func parseJoin(t *testing.T, engine *p.Engine[*astNode], in string) (string, bool) {
	t.Helper()
	toks := lex(in)
	end := toks[len(toks)-1].Span.End
	res, status, err := engine.Start(&tokSrc{toks: toks, endByte: end}, "").Run()
	if err != nil || status != p.Done || res == nil || len(res.children) == 0 || res.Info().Span.End != end {
		return "", false
	}
	return foldJoin(res.children[0]), true
}
func TestMixedJoinNestingAndRejections(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var toks []p.Token
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				toks = append(toks, tk)
			}
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), tokens: toks, children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) {
			return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("syntax error: %v", prob) },
	}
	g := p.Grammar{Start: "table_reference", Rules: map[string]p.Rule{"table_reference": Prosatable_reference()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	accept := []struct{ in, want string }{
		{"t1 JOIN t2 ON c1 JOIN t3 ON c2", "((t1 JOIN t2 ON c1) JOIN t3 ON c2)"},
		{"t1 JOIN t2 JOIN t3 ON c2 ON c1", "(t1 JOIN (t2 JOIN t3 ON c2) ON c1)"},
		{"t1 JOIN t2 JOIN t3 ON c2", "(t1 JOIN (t2 JOIN t3 ON c2))"},
		{"t1 CROSS JOIN t2", "(t1 CROSS JOIN t2)"},
		{"t1 NATURAL JOIN t2", "(t1 NATURAL JOIN t2)"},
		{"t1 LEFT JOIN t2 USING ( id )", "(t1 LEFT JOIN t2 USING id)"},
		{"t1 JOIN t2 ON c1 JOIN t3", "((t1 JOIN t2 ON c1) JOIN t3)"},
		{"t1 JOIN t2 JOIN t3 ON c2 JOIN t4 ON c3", "(t1 JOIN ((t2 JOIN t3 ON c2) JOIN t4 ON c3))"},
	}
	for _, tc := range accept {
		got, ok := parseJoin(t, engine, tc.in)
		if !ok {
			t.Fatalf("expected %q to parse", tc.in)
		}
		if got != tc.want {
			t.Fatalf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{
		"t1 LEFT JOIN t2",
		"t1 LEFT JOIN t2 JOIN t3 ON c1",
	} {
		if got, ok := parseJoin(t, engine, bad); ok {
			t.Fatalf("expected %q to be rejected, but parsed as %q", bad, got)
		}
	}
}
`)

	// Negative 1: ambiguous unbracketed precedence (equal to JOIN_SYM but shared with bracketed arm).
	negAmbig := `
%left JOIN_SYM ON_SYM
%token ID
%%
tref: ID | jtab ;
jtab:
    tref JOIN_SYM tref ON_SYM ID
  | tref JOIN_SYM tref %prec JOIN_SYM
  ;
`
	gAmbig, err := Parse(negAmbig)
	if err != nil {
		t.Fatal(err)
	}
	resAmbig, err := Convert(gAmbig, ConvertOptions{Roots: []string{"tref"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if resAmbig.Report.Compilable || len(resAmbig.Report.IndirectLeftRecursive) == 0 {
		t.Fatalf("expected ambiguous unbracketed join SCC to be refused, got %+v", resAmbig.Report)
	}

	// Negative 2: two bracketed arms sharing BOTH operator AND trailing qualifier first token.
	negOverlapQual := `
%left JOIN_SYM ON_SYM
%token ID EXTRA
%%
tref: ID | jtab ;
jtab:
    tref JOIN_SYM tref ON_SYM ID
  | tref JOIN_SYM tref ON_SYM ID EXTRA
  ;
`
	gOverlap, err := Parse(negOverlapQual)
	if err != nil {
		t.Fatal(err)
	}
	resOverlap, err := Convert(gOverlap, ConvertOptions{Roots: []string{"tref"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if resOverlap.Report.Compilable || len(resOverlap.Report.IndirectLeftRecursive) == 0 {
		t.Fatalf("expected overlapping bracketed qualifier join SCC to be refused, got %+v", resOverlap.Report)
	}
}
