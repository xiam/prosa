package gogen

import (
	"errors"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

func TestExprStandaloneRuntime(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "calc.prosa", `language Calc
skip WS = [" " | "\t" | "\r" | "\n"]+
token Number = [0-9]+
token NotKw = "NOT"
token AndKw = "AND"
token OrKw = "OR"
token IsKw = "IS"
token NullKw = "NULL"
token BetweenKw = "BETWEEN"
token CastOp = "::"
token Ident = [a-z]+

node Atom = Number | Ident | "(" Expr ")"
node TypeName = Ident
node CastTail = TypeName->type
node BetweenTail = Atom->low AndKw Atom->high

expr Expr = {
    atom Atom;
    prefix 30 "-" as UnaryMinus;
    prefix 15 NotKw as Not;
    infix left 20 "+" as Add;
    infix left 20 "-" as Sub;
    infix left 25 "*" as Mul;
    infix right 28 "^" as Pow;
    infix nonassoc 12 "=" as Eq;
    infix left 10 AndKw as And;
    infix left 5 OrKw as Or;
    postfix 40 CastOp as Cast tail CastTail;
    postfix 35 IsKw as IsNull tail NullKw;
    postfix 35 BetweenKw as Between tail BetweenTail;
}

root File = Expr->body
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "calc"})
	runGenerated(t, map[string]string{"parser.go": string(code), "parser_test.go": `package calc

import (
	"fmt"
	"strings"
	"testing"
)

func formatNode(n *Node) string {
	if n == nil {
		return "<nil>"
	}
	k := string(n.Info().Kind)
	switch k {
	case "Atom":
		if len(n.Children) == 1 {
			return "(" + formatNode(n.Children[0]) + ")"
		}
		if len(n.Tokens) == 1 {
			return n.Tokens[0].Text
		}
	case "TypeName":
		if len(n.Tokens) == 1 {
			return n.Tokens[0].Text
		}
	}
	var parts []string
	for _, c := range n.Children {
		parts = append(parts, formatNode(c))
	}
	return fmt.Sprintf("%s(%s)", k, strings.Join(parts, ", "))
}

func TestExprPrecedenceAndTails(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"-x", "UnaryMinus(x)"},
		{"NOT x", "Not(x)"},
		{"1 + 2 * 3", "Add(1, Mul(2, 3))"},
		{"1 - 2 - 3", "Sub(Sub(1, 2), 3)"},
		{"2 ^ 3 ^ 4", "Pow(2, Pow(3, 4))"},
		{"(1 + 2) * 3", "Mul((Add(1, 2)), 3)"},
		{"a = b AND c OR d", "Or(And(Eq(a, b), c), d)"},
		{"x::int", "Cast(x, CastTail(int))"},
		{"x IS NULL", "IsNull(x)"},
		{"x BETWEEN a AND b", "Between(x, BetweenTail(a, b))"},
	}
	for _, tc := range cases {
		root, err := Parse("in", tc.in)
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", tc.in, err)
		}
		body := root.Fields["body"][0].Node
		if got := formatNode(body); got != tc.want {
			t.Fatalf("%q: got %s, want %s", tc.in, got, tc.want)
		}
		sp := body.Info().Span
		if sp.Start != 0 || sp.End != len(tc.in) {
			t.Fatalf("%q: unexpected span [%d,%d)", tc.in, sp.Start, sp.End)
		}
	}

	// Non-associative equality rejects unparenthesized chain.
	if _, err := Parse("in", "a = b = c"); err == nil {
		t.Fatal("accepted chained nonassoc '='")
	}
}
`})
}

func TestExprHostPatternBindings(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "host_expr.prosa", `node Atom = Num | "(" Expr ")"
expr Expr = {
    atom Atom;
    infix left 10 PlusOp as Add;
    infix left 20 "*" as Mul;
}
`)
	// Remapped scanner kinds: Prosa PlusOp -> scanner ADD_TOK, Prosa "*" -> scanner STAR_TOK.
	b := &Bindings{
		Imports: map[string]string{
			"tree": "github.com/xiam/leafkit/tree",
		},
		Operands: map[string]Operand{
			"Num":    {Kind: "token", Rule: `p.Tok(p.Kind("NUM_TOK"))`},
			"PlusOp": {Kind: "token", Rule: `p.Tok(p.Kind("ADD_TOK"))`, Pattern: `p.Kind("ADD_TOK")`},
		},
		LiteralPatterns: map[string]string{
			"*": `p.Kind("STAR_TOK")`,
		},
		Rules: map[string]RuleBinding{
			"Atom": {Slot: `"atom"`, Kind: `tree.Kind("atom")`},
			"Expr": {Slot: `"expr"`},
		},
	}
	code := emit(t, compile(t, path, "Expr", b), Options{Package: "hostexpr", Bindings: b})
	runGenerated(t, map[string]string{"rules.go": string(code), "host_test.go": `package hostexpr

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
	if i < 0 || i >= len(n.children) {
		return nil, false
	}
	return n.children[i], true
}

type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func show(n *astNode) string {
	if string(n.env.Kind) == "atom" && len(n.children) == 0 && len(n.tokens) == 1 {
		return n.tokens[0].Text
	}
	var parts []string
	for _, c := range n.children {
		parts = append(parts, show(c))
	}
	return fmt.Sprintf("%s(%s)", n.env.Kind, strings.Join(parts, ", "))
}

func TestRemappedHostExpr(t *testing.T) {
	rules := map[string]p.Rule{"entry": ProsaExpr()}
	if err := ProsaRegisterRules(rules); err != nil {
		t.Fatal(err)
	}
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			n := &astNode{env: tree.NewEnvelope(b.Kind, b.Span)}
			for i := 0; i < b.Tokens.Len(); i++ {
				tok, _ := b.Tokens.At(i)
				n.tokens = append(n.tokens, tok)
			}
			for _, f := range b.Fields {
				n.children = append(n.children, f.Nodes...)
			}
			return n, nil
		},
		File:  func(sp tree.Span, ch []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: ch}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("parse: %v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	// Note the texts are NOT "PlusOp" or "*"; matching proves p.Pattern was used.
	toks := []p.Token{
		{Kind: "NUM_TOK", Text: "1", Span: tree.Span{Source: "test", Start: 0, End: 1}},
		{Kind: "ADD_TOK", Text: "plus", Span: tree.Span{Source: "test", Start: 1, End: 2}},
		{Kind: "NUM_TOK", Text: "2", Span: tree.Span{Source: "test", Start: 2, End: 3}},
		{Kind: "STAR_TOK", Text: "times", Span: tree.Span{Source: "test", Start: 3, End: 4}},
		{Kind: "NUM_TOK", Text: "3", Span: tree.Span{Source: "test", Start: 4, End: 5}},
	}
	file, _, err := engine.Start(&src{toks}, "").Run()
	if err != nil {
		t.Fatal(err)
	}
	if got := show(file.children[0]); got != "Add(1, Mul(2, 3))" {
		t.Fatalf("got %s, want Add(1, Mul(2, 3))", got)
	}
}
`})

	// Missing Operand.Pattern on expr operator fails at defining expression with BindingError.
	missingPat := &Bindings{
		Operands: map[string]Operand{
			"Num":    {Kind: "token", Rule: `p.Tok(p.Kind("NUM_TOK"))`},
			"PlusOp": {Kind: "token", Rule: `p.Tok(p.Kind("ADD_TOK"))`},
		},
		Rules: map[string]RuleBinding{"Atom": {}, "Expr": {}},
	}
	_, err := Generate(compile(t, path, "Expr", missingPat), Options{Package: "hostexpr", Bindings: missingPat})
	var bindErr *BindingError
	var diag *f.Diagnostic
	if !errors.As(err, &bindErr) || !errors.As(err, &diag) || diag.Line != 4 || !strings.Contains(diag.Message, "missing host pattern binding") {
		t.Fatalf("expected defining-expr BindingError for missing Pattern, got %#v (%v)", diag, err)
	}

	// Literal rule override without matching LiteralPatterns fails at defining expression with BindingError.
	shadowedLit := &Bindings{
		Imports: map[string]string{
			"tree": "github.com/xiam/leafkit/tree",
		},
		Operands: map[string]Operand{
			"Num":    {Kind: "token", Rule: `p.Tok(p.Kind("NUM_TOK"))`},
			"PlusOp": {Kind: "token", Rule: `p.Tok(p.Kind("ADD_TOK"))`, Pattern: `p.Kind("ADD_TOK")`},
		},
		Literals: map[string]string{
			"*": `p.Tok(p.Kind("STAR_TOK"))`,
		},
		Rules: map[string]RuleBinding{"Atom": {}, "Expr": {}},
	}
	_, err = Generate(compile(t, path, "Expr", shadowedLit), Options{Package: "hostexpr", Bindings: shadowedLit})
	if !errors.As(err, &bindErr) || !errors.As(err, &diag) || diag.Line != 5 || !strings.Contains(diag.Message, "without a matching literalPatterns binding") {
		t.Fatalf("expected defining-expr BindingError for shadowed literal, got %#v (%v)", diag, err)
	}
}

func TestDefaultRulesHostBindings(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "multi.prosa", `node Leaf = Ident->name
node Atom = Leaf | "(" Expr ")"
expr Expr = {
    atom Atom;
    infix left 10 "+" as Add;
}
node Stmt = "SET" Ident->target "=" Expr->rhs
`)
	// Only external tokens + defaultRules (+ one optional explicit override on Leaf).
	b := &Bindings{
		Imports: map[string]string{
			"tree": "github.com/xiam/leafkit/tree",
		},
		Operands: map[string]Operand{
			"Ident": {Kind: "token", Rule: `p.Tok(p.Kind("IDENT"))`},
		},
		DefaultRules: &DefaultRules{
			SlotPrefix:   "pg.",
			KindPrefix:   "pg:",
			ChoicePolicy: "longest",
		},
		Rules: map[string]RuleBinding{
			"Leaf": {
				Slot:       `"pg.Leaf"`,
				Kind:       `tree.Kind("pg:Leaf")`,
				ExactToken: "Ident",
				Fields:     map[string]Field{"name": {Operand: "Ident", Shape: "required"}},
			},
		},
	}
	code := emit(t, compile(t, path, "Stmt", b), Options{Package: "multi", Bindings: b})
	if !strings.Contains(string(code), `Kind: "pg:Add"`) || !strings.Contains(string(code), `"pg:Stmt"`) || !strings.Contains(string(code), "Policy: p.Longest") {
		t.Fatalf("unexpected defaultRules generated code:\n%s", code)
	}
	runGenerated(t, map[string]string{"rules.go": string(code), "multi_test.go": `package multi

import (
	"fmt"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type n struct {
	env      tree.Envelope
	children []*n
}
func (x *n) Info() tree.Envelope { return x.env }
func (x *n) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(x.children) {
		return nil, false
	}
	return x.children[i], true
}

type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func TestMultiDefaultRules(t *testing.T) {
	rules := map[string]p.Rule{"entry": ProsaStmt()}
	if err := ProsaRegisterRules(rules); err != nil {
		t.Fatal(err)
	}
	builders := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) {
			out := &n{env: tree.NewEnvelope(b.Kind, b.Span)}
			for _, f := range b.Fields {
				out.children = append(out.children, f.Nodes...)
			}
			return out, nil
		},
		File:  func(sp tree.Span, ch []*n, _ []p.Trivia) (*n, error) { return &n{env: tree.NewEnvelope("$file", sp), children: ch}, nil },
		Error: func(_ string, prob p.Problem) (*n, error) { return nil, fmt.Errorf("parse: %v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	toks := []p.Token{
		{Kind: "KW", Text: "SET", Span: tree.Span{Source: "test", Start: 0, End: 1}},
		{Kind: "IDENT", Text: "x", Span: tree.Span{Source: "test", Start: 1, End: 2}},
		{Kind: "OP", Text: "=", Span: tree.Span{Source: "test", Start: 2, End: 3}},
		{Kind: "IDENT", Text: "a", Span: tree.Span{Source: "test", Start: 3, End: 4}},
		{Kind: "OP", Text: "+", Span: tree.Span{Source: "test", Start: 4, End: 5}},
		{Kind: "IDENT", Text: "b", Span: tree.Span{Source: "test", Start: 5, End: 6}},
	}
	file, _, err := engine.Start(&src{toks}, "").Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(file.children) != 1 || file.children[0].env.Kind != "pg:Stmt" {
		t.Fatalf("unexpected root: %#v", file.children)
	}
}
`})

	// Omitting defaultRules preserves strict missing-binding error.
	strict := &Bindings{
		Operands: b.Operands,
		Rules:    b.Rules,
	}
	if _, err := Generate(compile(t, path, "Stmt", strict), Options{Package: "multi", Bindings: strict}); err == nil || !strings.Contains(err.Error(), "missing host rule binding") {
		t.Fatalf("expected strict missing host rule binding error, got %v", err)
	}

	// Explicit expr binding in Rules must NOT inherit DefaultRules slotPrefix/kindPrefix
	// when DefaultRules is enabled for other declarations.
	mixedPath := put(t, dir, "mixed_expr.prosa", `node Wrapper = Expr
expr Expr = {
    atom "x";
    infix left 10 "+" as Add;
}
`)
	mixed := &Bindings{
		DefaultRules: &DefaultRules{
			SlotPrefix: "default.",
			KindPrefix: "default:",
		},
		Rules: map[string]RuleBinding{
			"Expr": {},
		},
	}
	mixedCode := emit(t, compile(t, mixedPath, "Wrapper", mixed), Options{Package: "mixed", Bindings: mixed})
	if !strings.Contains(string(mixedCode), `p.Make("default.Wrapper", "default:Wrapper"`) {
		t.Fatalf("expected auto-bound Wrapper to use defaultRules prefixes:\n%s", mixedCode)
	}
	if !strings.Contains(string(mixedCode), `p.Expr("Expr",`) || !strings.Contains(string(mixedCode), `Kind: "Add"`) {
		t.Fatalf("explicitly bound Expr must preserve slot \"Expr\" and kind \"Add\":\n%s", mixedCode)
	}
	if strings.Contains(string(mixedCode), `"default.Expr"`) || strings.Contains(string(mixedCode), `"default:Add"`) {
		t.Fatalf("explicitly bound Expr unexpectedly inherited defaultRules prefixes:\n%s", mixedCode)
	}
	runGenerated(t, map[string]string{"rules.go": string(mixedCode), "mixed_test.go": `package mixed

import (
	"fmt"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type n struct {
	env      tree.Envelope
	children []*n
}
func (x *n) Info() tree.Envelope { return x.env }
func (x *n) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(x.children) {
		return nil, false
	}
	return x.children[i], true
}

type src struct{ toks []p.Token }
func (s *src) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*src) DiscardBefore(int) {}
func (s *src) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func TestExplicitExprPreservesSlotAndKind(t *testing.T) {
	builders := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) {
			out := &n{env: tree.NewEnvelope(b.Kind, b.Span)}
			for _, f := range b.Fields {
				out.children = append(out.children, f.Nodes...)
			}
			return out, nil
		},
		File:  func(sp tree.Span, ch []*n, _ []p.Trivia) (*n, error) { return &n{env: tree.NewEnvelope("$file", sp), children: ch}, nil },
		Error: func(_ string, prob p.Problem) (*n, error) { return nil, fmt.Errorf("parse: %v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaWrapper()}}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	toks := []p.Token{
		{Kind: "X", Text: "x", Span: tree.Span{Source: "test", Start: 0, End: 1}},
		{Kind: "PLUS", Text: "+", Span: tree.Span{Source: "test", Start: 1, End: 2}},
		{Kind: "X", Text: "x", Span: tree.Span{Source: "test", Start: 2, End: 3}},
	}
	file, _, err := engine.Start(&src{toks}, "").Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(file.children) != 1 || file.children[0].env.Kind != "default:Wrapper" || len(file.children[0].children) != 1 || file.children[0].children[0].env.Kind != "Add" {
		t.Fatalf("unexpected tree kinds: %#v", file.children)
	}
}
`})

	// DefaultRules lookahead > 0 with choicePolicy "longest" (either in DefaultRules
	// or inherited from Options.ChoicePolicy) must fail before emitting Go.
	longestLookaheadPath := put(t, dir, "longest_la.prosa", `expr E = {
    atom "x" | "x" "y";
    infix left 10 "+" as Add;
}
`)
	badLA := &Bindings{
		DefaultRules: &DefaultRules{
			ChoicePolicy: "longest",
			Lookahead:    2,
		},
	}
	var bindErr *BindingError
	if _, err := Generate(compile(t, longestLookaheadPath, "E", badLA), Options{Package: "badla", Bindings: badLA}); !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "lookahead applies only to choicePolicy first") {
		t.Fatalf("expected BindingError for defaultRules longest+lookahead, got %v", err)
	}
	inheritedLA := &Bindings{
		DefaultRules: &DefaultRules{
			Lookahead: 2,
		},
	}
	if _, err := Generate(compile(t, longestLookaheadPath, "E", inheritedLA), Options{Package: "badla", Bindings: inheritedLA, ChoicePolicy: "longest"}); !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "lookahead applies only to choicePolicy first") {
		t.Fatalf("expected BindingError for inherited longest+lookahead, got %v", err)
	}
	// Valid combinations: First with lookahead > 0, and Longest with lookahead == 0.
	firstLA := &Bindings{DefaultRules: &DefaultRules{ChoicePolicy: "first", Lookahead: 2}}
	firstCode := emit(t, compile(t, longestLookaheadPath, "E", firstLA), Options{Package: "validla", Bindings: firstLA})
	longestZero := &Bindings{DefaultRules: &DefaultRules{ChoicePolicy: "longest", Lookahead: 0}}
	longestCode := emit(t, compile(t, longestLookaheadPath, "E", longestZero), Options{Package: "validla", Bindings: longestZero})
	runGenerated(t, map[string]string{"first.go": string(firstCode), "check_test.go": `package validla

import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type n struct{ env tree.Envelope }
func (x *n) Info() tree.Envelope { return x.env }
func (*n) Child(int) (tree.Node, bool) { return nil, false }
func TestConfigureFirstWithLookahead(t *testing.T) {
	b := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) { return &n{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*n, _ []p.Trivia) (*n, error) { return &n{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, _ p.Problem) (*n, error) { return nil, nil },
	}
	if _, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaE()}}, b, p.Limits{}); err != nil {
		t.Fatal(err)
	}
}
`})
	runGenerated(t, map[string]string{"longest.go": string(longestCode), "check_test.go": `package validla

import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type n struct{ env tree.Envelope }
func (x *n) Info() tree.Envelope { return x.env }
func (*n) Child(int) (tree.Node, bool) { return nil, false }
func TestConfigureLongestWithZeroLookahead(t *testing.T) {
	b := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) { return &n{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*n, _ []p.Trivia) (*n, error) { return &n{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, _ p.Problem) (*n, error) { return nil, nil },
	}
	if _, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaE()}}, b, p.Limits{}); err != nil {
		t.Fatal(err)
	}
}
`})

	// Strict host rule with no multi-alternative choice and lookahead > 0 must remain
	// accepted under inherited Options.ChoicePolicy="longest" (it emits no p.Choose),
	// whereas a strict host rule emitting p.Choose with lookahead > 0 is rejected.
	choiceFreePath := put(t, dir, "choice_free.prosa", `node R = "x"`)
	strictChoiceFree := &Bindings{
		Rules: map[string]RuleBinding{
			"R": {Slot: `"root"`, Kind: `"Root"`, Lookahead: 2},
		},
	}
	cfProg := compile(t, choiceFreePath, "R", strictChoiceFree)
	cfCode := emit(t, cfProg, Options{Package: "strictcf", Bindings: strictChoiceFree, ChoicePolicy: "longest"})
	runGenerated(t, map[string]string{"cf.go": string(cfCode), "check_test.go": `package strictcf

import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type n struct{ env tree.Envelope }
func (x *n) Info() tree.Envelope { return x.env }
func (*n) Child(int) (tree.Node, bool) { return nil, false }
func TestConfigureStrictChoiceFreeLongest(t *testing.T) {
	b := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) { return &n{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*n, _ []p.Trivia) (*n, error) { return &n{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, _ p.Problem) (*n, error) { return nil, nil },
	}
	if _, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaR()}}, b, p.Limits{}); err != nil {
		t.Fatal(err)
	}
}
`})
	multiChoicePath := put(t, dir, "multi_choice.prosa", `node R = "x" | "y"`)
	mcProg := compile(t, multiChoicePath, "R", strictChoiceFree)
	if _, err := Generate(mcProg, Options{Package: "strictmc", Bindings: strictChoiceFree, ChoicePolicy: "longest"}); !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "lookahead applies only to choicePolicy first") {
		t.Fatalf("Generate expected BindingError for strict multi-choice rule with longest+lookahead, got %v", err)
	}
	// Exact-zero repetition discards its operand (no p.Choose emitted), even with leading zeros ({00}),
	// whereas {01} emits p.Choose and must still be rejected.
	deadChoicePath := put(t, dir, "dead_choice.prosa", `node R = ("a" | "b"){00} "x"`)
	dcProg := compile(t, deadChoicePath, "R", strictChoiceFree)
	dcCode := emit(t, dcProg, Options{Package: "strictdc", Bindings: strictChoiceFree, ChoicePolicy: "longest"})
	runGenerated(t, map[string]string{"dc.go": string(dcCode), "check_test.go": `package strictdc

import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type n struct{ env tree.Envelope }
func (x *n) Info() tree.Envelope { return x.env }
func (*n) Child(int) (tree.Node, bool) { return nil, false }
func TestConfigureStrictDeadChoiceLongest(t *testing.T) {
	b := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) { return &n{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*n, _ []p.Trivia) (*n, error) { return &n{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, _ p.Problem) (*n, error) { return nil, nil },
	}
	if _, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaR()}}, b, p.Limits{}); err != nil {
		t.Fatal(err)
	}
}
`})
	liveExactChoicePath := put(t, dir, "live_exact_choice.prosa", `node R = ("a" | "b"){01} "x"`)
	lecProg := compile(t, liveExactChoicePath, "R", strictChoiceFree)
	if _, err := Generate(lecProg, Options{Package: "strictlec", Bindings: strictChoiceFree, ChoicePolicy: "longest"}); !errors.As(err, &bindErr) || !strings.Contains(err.Error(), "lookahead applies only to choicePolicy first") {
		t.Fatalf("Generate expected BindingError for live {01} choice rule with longest+lookahead, got %v", err)
	}

	// Host literal override ("x": "p.Seq()") invalidates sole atom consumption proof,
	// while an atom pairing the overridden literal with a separately consuming term configures cleanly.
	soleOverridePath := put(t, dir, "sole_override.prosa", `expr E = {
    atom "x";
    infix left 10 "+" as Add;
}
`)
	overrideBindings := &Bindings{
		DefaultRules: &DefaultRules{},
		Literals:     map[string]string{"x": "p.Seq()"},
	}
	var diag *f.Diagnostic
	if _, err := Generate(compile(t, soleOverridePath, "E", overrideBindings), Options{Package: "badov", Bindings: overrideBindings}); !errors.As(err, &diag) || diag.Line != 2 || !strings.Contains(diag.Message, "expression atom must consume at least one token") {
		t.Fatalf("expected defining-atom error for sole overridden literal, got %#v (%v)", diag, err)
	}
	pairedOverridePath := put(t, dir, "paired_override.prosa", `expr E = {
    atom "x" "y";
    infix left 10 "+" as Add;
}
`)
	pairedCode := emit(t, compile(t, pairedOverridePath, "E", overrideBindings), Options{Package: "pairedov", Bindings: overrideBindings})
	runGenerated(t, map[string]string{"rules.go": string(pairedCode), "paired_test.go": `package pairedov

import (
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type n struct{ env tree.Envelope }
func (x *n) Info() tree.Envelope { return x.env }
func (*n) Child(int) (tree.Node, bool) { return nil, false }
func TestConfigurePairedOverride(t *testing.T) {
	b := p.Builders[*n]{
		Node: func(b p.Build[*n]) (*n, error) { return &n{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File: func(sp tree.Span, _ []*n, _ []p.Trivia) (*n, error) { return &n{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, _ p.Problem) (*n, error) { return nil, nil },
	}
	if _, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": ProsaE()}}, b, p.Limits{}); err != nil {
		t.Fatal(err)
	}
}
`})
}

func TestExprZeroProgressRejected(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "bad_expr.prosa", `language Bad
token Ident = [a-z]+
expr E = {
    atom E | Ident;
    infix left 10 "+" as Add;
}
root File = E
`)
	_, err := Generate(compile(t, path, "", nil), Options{Package: "bad"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || !strings.Contains(d.Message, "zero-progress") {
		t.Fatalf("expected zero-progress diagnostic on left-recursive expr atom, got %v", err)
	}
}

func TestExprNullableAtomRejected(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantLine int
	}{
		{
			name: "optional-atom",
			src: `language Bad
expr E = {
    atom "x"?;
    infix left 1 "+";
}
root R = E
`,
			wantLine: 3,
		},
		{
			name: "nullable-node-atom",
			src: `language Bad
node Opt = "x"?
expr E = {
    atom Opt;
    infix left 1 "+";
}
root R = E
`,
			wantLine: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := put(t, dir, "nullable.prosa", tc.src)
			_, err := Generate(compile(t, path, "", nil), Options{Package: "bad"})
			var d *f.Diagnostic
			if !errors.As(err, &d) || d.Line != tc.wantLine || !strings.Contains(d.Message, "expression atom must consume at least one token") {
				t.Fatalf("expected defining-atom diagnostic on line %d, got %#v (%v)", tc.wantLine, d, err)
			}
		})
	}
}

func TestExprBareAtomCaptureCardinality(t *testing.T) {
	dir := t.TempDir()
	// Bare atom emits two tokens ("a" "b"), so capturing E->value must fail validation.
	badPath := put(t, dir, "bad_capture.prosa", `language BadCap
expr E = {
    atom "a" "b";
    infix left 1 "+";
}
root R = E->value
`)
	_, err := Generate(compile(t, badPath, "", nil), Options{Package: "badcap"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || !strings.Contains(d.Message, "capture value must yield exactly one direct token or node") {
		t.Fatalf("expected single-value capture error for multi-token bare atom, got %#v (%v)", d, err)
	}

	// Single-value atom ("a") passes validation and yields exactly one captured value
	// both when parsed as a bare atom ("a") and when reduced by an operator ("a+a").
	goodPath := put(t, dir, "good_capture.prosa", `language GoodCap
expr E = {
    atom "a";
    infix left 1 "+" as Add;
}
root R = E->value
`)
	code := emit(t, compile(t, goodPath, "", nil), Options{Package: "goodcap"})
	runGenerated(t, map[string]string{"parser.go": string(code), "cap_test.go": `package goodcap

import "testing"

func TestBareAndReducedExprCapture(t *testing.T) {
	for _, tc := range []struct {
		in       string
		wantNode bool
	}{
		{"a", false},
		{"a+a", true},
	} {
		root, err := Parse("in", tc.in)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		vals := root.Fields["value"]
		if len(vals) != 1 {
			t.Fatalf("%q: got %d captured values, want 1", tc.in, len(vals))
		}
		if gotNode := vals[0].Node != nil; gotNode != tc.wantNode {
			t.Fatalf("%q: captured node=%v, want %v", tc.in, gotNode, tc.wantNode)
		}
	}
}
`})
}

func TestStrictHostPreservesNonLeafKitTreeImportAlias(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "strict_tree.prosa", `node R = "x"
`)
	b := &Bindings{
		Imports: map[string]string{
			"tree": "strings",
		},
		Rules: map[string]RuleBinding{
			"R": {
				Slot: `tree.Clone("root")`,
				Kind: `"root"`,
			},
		},
	}
	code := emit(t, compile(t, path, "R", b), Options{Package: "stricttree", Bindings: b})
	if !strings.Contains(string(code), `tree "strings"`) {
		t.Fatalf("expected host tree alias to strings in generated code:\n%s", code)
	}
	runGenerated(t, map[string]string{"rules.go": string(code), "strict_test.go": `package stricttree

import "testing"

func TestRuleCompiles(t *testing.T) {
	_ = ProsaR()
}
`})
}

func TestExprStandaloneSelectedEntry(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "frag.prosa", `expr E = {
    atom "x";
    infix left 1 "+" as Add;
}
`)
	code := emit(t, compile(t, path, "E", nil), Options{Package: "sel"})
	runGenerated(t, map[string]string{"parser.go": string(code), "sel_test.go": `package sel

import "testing"

func TestSelectedStandaloneExprBareAndReduced(t *testing.T) {
	bare, err := Parse("probe", "x")
	if err != nil {
		t.Fatalf("bare atom failed: %v", err)
	}
	if string(bare.Info().Kind) != "E" || len(bare.Tokens) != 1 || bare.Tokens[0].Text != "x" {
		t.Fatalf("unexpected bare root: kind=%s tokens=%v children=%d", bare.Info().Kind, bare.Tokens, len(bare.Children))
	}

	reduced, err := Parse("probe", "x+x")
	if err != nil {
		t.Fatalf("reduced expr failed: %v", err)
	}
	if string(reduced.Info().Kind) != "E" || len(reduced.Children) != 1 || string(reduced.Children[0].Info().Kind) != "Add" {
		t.Fatalf("unexpected reduced root: kind=%s children=%d", reduced.Info().Kind, len(reduced.Children))
	}
}
`})
}

func TestExprDirectCapturesRejectedAndNamedNodesSupported(t *testing.T) {
	dir := t.TempDir()
	// 1. Standalone direct atom capture rejected at defining capture span.
	atomCapPath := put(t, dir, "atom_cap.prosa", `language BadAtomCap
expr E = {
    atom "x"->base;
    infix left 1 "+" as Add;
}
root File = E
`)
	_, err := Generate(compile(t, atomCapPath, "", nil), Options{Package: "bad"})
	var d *f.Diagnostic
	if !errors.As(err, &d) || d.Line != 3 || !strings.Contains(d.Message, "direct captures are unsupported inside expr declarations") {
		t.Fatalf("expected direct-capture diagnostic on line 3, got %#v (%v)", d, err)
	}

	// 2. Strict host direct postfix tail capture rejected at defining capture span.
	tailCapPath := put(t, dir, "tail_cap.prosa", `expr E = {
    atom "x";
    postfix 1 ":" as Cast tail TailToken->target;
}
`)
	hostBindings := &Bindings{
		Operands: map[string]Operand{
			"TailToken": {Kind: "token", Rule: `p.Tok(p.Kind("TAIL"))`},
		},
		Rules: map[string]RuleBinding{
			"E": {
				Slot:   `"expr"`,
				Fields: map[string]Field{"target": {Operand: "TailToken", Shape: "required"}},
			},
		},
	}
	_, err = Generate(compile(t, tailCapPath, "E", hostBindings), Options{Package: "badhost", Bindings: hostBindings})
	if !errors.As(err, &d) || d.Line != 3 || !strings.Contains(d.Message, "direct captures are unsupported inside expr declarations") {
		t.Fatalf("expected direct-capture diagnostic on line 3 in host mode, got %#v (%v)", d, err)
	}

	// 3. Named node wrapper for postfix tail capture works in strict host mode.
	wrappedPath := put(t, dir, "wrapped_tail.prosa", `node CastTarget = TailToken->target
expr E = {
    atom "x";
    postfix 1 ":" as Cast tail CastTarget;
}
`)
	wrappedBindings := &Bindings{
		Operands: map[string]Operand{
			"TailToken": {Kind: "token", Rule: `p.Tok(p.Kind("TAIL"))`},
		},
		Rules: map[string]RuleBinding{
			"CastTarget": {
				Slot:   `"cast_target"`,
				Kind:   `"CastTarget"`,
				Fields: map[string]Field{"target": {Operand: "TailToken", Shape: "required"}},
			},
			"E": {
				Slot: `"expr"`,
			},
		},
	}
	code := emit(t, compile(t, wrappedPath, "E", wrappedBindings), Options{Package: "wrappedhost", Bindings: wrappedBindings})
	if !strings.Contains(string(code), `ProsaCastTarget()`) {
		t.Fatalf("expected named tail node call in generated code:\n%s", code)
	}
}

func TestExprHostTreeParameterDoesNotShadowKind(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "param_tree.prosa", `expr E = {
    atom Atom;
    infix left 1 "+" as Add;
}
`)
	b := &Bindings{
		Operands: map[string]Operand{
			"Atom": {Kind: "token", Rule: `tree`},
		},
		Rules: map[string]RuleBinding{
			"E": {
				Slot:       `"expr"`,
				Parameters: []Parameter{{Name: "tree", Type: "p.Rule"}},
				Arguments:  []string{"tree"},
			},
		},
	}
	code := emit(t, compile(t, path, "E", b), Options{Package: "paramtree", Bindings: b})
	runGenerated(t, map[string]string{"rules.go": string(code), "param_test.go": `package paramtree

import (
	"testing"

	p "github.com/xiam/leafkit/parser"
)

func TestCompilesWithTreeParameter(t *testing.T) {
	_ = ProsaE(p.Tok(p.Kind("ATOM")))
}
`})
}

func TestHostRecursiveTokenPatternAndSharedRefRegistration(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "rec_tok.prosa", `node Shared = Atom
node Expr = NotTok Expr | Shared
`)
	// Token operand WITH Pattern proves progress and registers Shared via p.Ref.
	bWithPat := &Bindings{
		Operands: map[string]Operand{
			"NotTok": {Kind: "token", Rule: `p.Tok(p.Kind("NOT"))`, Pattern: `p.Kind("NOT")`},
			"Atom":   {Kind: "token", Rule: `p.Tok(p.Kind("ATOM"))`, Pattern: `p.Kind("ATOM")`},
		},
		DefaultRules: &DefaultRules{},
	}
	code := emit(t, compile(t, path, "Expr", bWithPat), Options{Package: "rectok", Bindings: bWithPat, ChoicePolicy: "longest"})
	s := string(code)
	if !strings.Contains(s, `p.Ref("ProsaShared")`) || !strings.Contains(s, `"ProsaShared"`) {
		t.Fatalf("expected shared non-recursive rule ProsaShared to be referenced and registered via p.Ref:\n%s", s)
	}

	// Token operand WITH Pattern but a nullable Rule (p.Opt(...)) must still be
	// rejected as zero-progress because the emitted node rule does not prove a
	// token take.
	bNullableRule := &Bindings{
		Operands: map[string]Operand{
			"NotTok": {Kind: "token", Rule: `p.Opt(p.Tok(p.Kind("NOT")))`, Pattern: `p.Kind("NOT")`},
			"Atom":   {Kind: "token", Rule: `p.Tok(p.Kind("ATOM"))`, Pattern: `p.Kind("ATOM")`},
		},
		DefaultRules: &DefaultRules{},
	}
	if _, err := Generate(compile(t, path, "Expr", bNullableRule), Options{Package: "rectok3", Bindings: bNullableRule}); err == nil || !strings.Contains(err.Error(), "zero-progress") {
		t.Fatalf("expected zero-progress error when external token operand uses nullable Rule with Pattern, got %v", err)
	}

	// Token operand WITHOUT Pattern remains conservatively non-consuming.
	bNoPat := &Bindings{
		Operands: map[string]Operand{
			"NotTok": {Kind: "token", Rule: `p.Tok(p.Kind("NOT"))`},
			"Atom":   {Kind: "token", Rule: `p.Tok(p.Kind("ATOM"))`},
		},
		DefaultRules: &DefaultRules{},
	}
	if _, err := Generate(compile(t, path, "Expr", bNoPat), Options{Package: "rectok2", Bindings: bNoPat}); err == nil || !strings.Contains(err.Error(), "zero-progress") {
		t.Fatalf("expected zero-progress error when external token operand omits pattern, got %v", err)
	}
}
