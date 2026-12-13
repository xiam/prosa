package yaccimport

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/xiam/prosa/yaccimport/internal/testutil"
)

func testTokenBindingsJSON(t *testing.T, extTokens []string) []byte {
	t.Helper()
	data, err := GenerateTokenBindings(extTokens)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runGeneratedGoTest(t *testing.T, pkg string, prosaSrc string, root string, extTokens []string, testGoSrc string) {
	t.Helper()
	testutil.RunGeneratedGoTest(t, pkg, prosaSrc, root, testTokenBindingsJSON(t, extTokens), testGoSrc)
}

func TestSyntheticFullAExprRestrictedBExprSCCAndUpdateRuntime(t *testing.T) {
	const synthSQLY = `
%token IDENT ICONST SCONST Op
%token SELECT UPDATE SET AS FROM JOIN CROSS NATURAL ON
%token UNION INTERSECT EXCEPT ALL
%token AND OR NOT NOT_LA
%token IS ISNULL NOTNULL NULL_P TRUE_P FALSE_P DISTINCT DOCUMENT_P
%token BETWEEN IN_P LIKE ILIKE ANY SOME ARRAY OPERATOR
%token AT TIME ZONE LOCAL COLLATE TYPECAST
%token LESS_EQUALS GREATER_EQUALS NOT_EQUALS

%left UNION EXCEPT
%left INTERSECT
%left OR
%left AND
%right NOT
%nonassoc IS ISNULL NOTNULL
%nonassoc '<' '>' '=' LESS_EQUALS GREATER_EQUALS NOT_EQUALS
%nonassoc BETWEEN IN_P LIKE ILIKE NOT_LA
%nonassoc IDENT SET
%left Op OPERATOR
%left '+' '-'
%left '*' '/' '%'
%left '^'
%left AT
%left COLLATE
%right UMINUS
%left '(' ')'
%left TYPECAST
%left JOIN CROSS NATURAL

%%

stmt:
    SelectStmt
    | UpdateStmt
    ;

SelectStmt:
    select_clause
    ;

select_clause:
    simple_select
    | select_with_parens
    ;

select_with_parens:
    '(' select_clause ')'
    ;

simple_select:
    SELECT a_expr opt_from
    | select_clause UNION opt_all select_clause
    | select_clause INTERSECT opt_all select_clause
    | select_clause EXCEPT opt_all select_clause
    ;

opt_all:
    ALL
    | /*EMPTY*/
    ;

opt_from:
    FROM table_ref
    | /*EMPTY*/
    ;

table_ref:
    IDENT
    | joined_table
    | '(' joined_table ')'
    ;

joined_table:
    '(' joined_table ')'
    | table_ref CROSS JOIN table_ref
    | table_ref JOIN table_ref join_qual
    | table_ref NATURAL JOIN table_ref
    ;

join_qual:
    ON a_expr
    ;

UpdateStmt:
    UPDATE relation_expr_opt_alias SET ColId '=' a_expr
    ;

relation_expr_opt_alias:
    IDENT %prec UMINUS
    | IDENT ColId
    | IDENT AS ColId
    ;

ColId:
    IDENT
    | unreserved_keyword
    ;

unreserved_keyword:
    SET
    ;

c_expr:
    ICONST
    | SCONST
    | TRUE_P
    | FALSE_P
    | IDENT
    | ARRAY '[' a_expr ']'
    | '(' a_expr ')'
    | select_with_parens
    ;

qual_Op:
    Op
    | OPERATOR '(' IDENT '.' any_op ')'
    ;

any_op:
    Op | '+' | '='
    ;

MathOp:
    '+' | '-' | '*' | '/' | '%' | '^' | '<' | '>' | '=' | LESS_EQUALS | GREATER_EQUALS | NOT_EQUALS
    ;

all_Op:
    Op
    | MathOp
    ;

subquery_Op:
    all_Op
    | OPERATOR '(' IDENT '.' any_op ')'
    | LIKE
    | NOT_LA LIKE
    | ILIKE
    | NOT_LA ILIKE
    ;

sub_type:
    ANY
    | SOME
    | ALL
    ;

expr_list:
    a_expr
    | expr_list ',' a_expr
    ;

a_expr:
    c_expr
    | a_expr TYPECAST IDENT
    | a_expr COLLATE IDENT
    | a_expr AT TIME ZONE a_expr %prec AT
    | a_expr AT LOCAL %prec AT
    | '+' a_expr %prec UMINUS
    | '-' a_expr %prec UMINUS
    | a_expr '+' a_expr
    | a_expr '-' a_expr
    | a_expr '*' a_expr
    | a_expr '/' a_expr
    | a_expr '%' a_expr
    | a_expr '^' a_expr
    | a_expr '<' a_expr
    | a_expr '>' a_expr
    | a_expr '=' a_expr
    | a_expr LESS_EQUALS a_expr
    | a_expr GREATER_EQUALS a_expr
    | a_expr NOT_EQUALS a_expr
    | a_expr qual_Op a_expr %prec Op
    | qual_Op a_expr %prec Op
    | a_expr AND a_expr
    | a_expr OR a_expr
    | NOT a_expr
    | NOT_LA a_expr %prec NOT
    | a_expr LIKE a_expr
    | a_expr NOT_LA LIKE a_expr %prec NOT_LA
    | a_expr IS NULL_P %prec IS
    | a_expr IS NOT NULL_P %prec IS
    | a_expr IS DISTINCT FROM a_expr %prec IS
    | a_expr IS NOT DISTINCT FROM a_expr %prec IS
    | a_expr BETWEEN b_expr AND a_expr %prec BETWEEN
    | a_expr NOT_LA BETWEEN b_expr AND a_expr %prec NOT_LA
    | a_expr IN_P '(' expr_list ')'
    | a_expr NOT_LA IN_P '(' expr_list ')'
    | a_expr subquery_Op sub_type select_with_parens %prec Op
    | a_expr subquery_Op sub_type '(' a_expr ')' %prec Op
    ;

b_expr:
    c_expr
    | b_expr TYPECAST IDENT
    | '+' b_expr %prec UMINUS
    | '-' b_expr %prec UMINUS
    | b_expr '+' b_expr
    | b_expr '-' b_expr
    | b_expr '*' b_expr
    | b_expr '/' b_expr
    | b_expr '%' b_expr
    | b_expr '^' b_expr
    | b_expr '<' b_expr
    | b_expr '>' b_expr
    | b_expr '=' b_expr
    | b_expr qual_Op b_expr %prec Op
    | qual_Op b_expr %prec Op
    | b_expr IS DISTINCT FROM b_expr %prec IS
    | b_expr IS NOT DISTINCT FROM b_expr %prec IS
    | b_expr IS DOCUMENT_P %prec IS
    | b_expr IS NOT DOCUMENT_P %prec IS
    ;
%%
`
	g, err := Parse(synthSQLY)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"stmt"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.LoweredPrecRules) != 2 || len(res.Report.LoweredSCCs) != 2 || len(res.Report.LoweredNonOpPrec) != 1 {
		t.Fatalf("unexpected report: %+v", res.Report)
	}
	if res.Report.LoweredNonOpPrec[0].SynthesizedRule != "ColId_except_SET" {
		t.Fatalf("expected ColId_except_SET, got %+v", res.Report.LoweredNonOpPrec)
	}

	testSrc := `package synthsql

import (
	"fmt"
	"strings"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	env      tree.Envelope
	children []*astNode
}
func (n *astNode) Info() tree.Envelope           { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }

type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func lex(s string) []p.Token {
	kw := map[string]string{
		"SELECT": "SELECT", "UPDATE": "UPDATE", "SET": "SET", "AS": "AS", "FROM": "FROM",
		"JOIN": "JOIN", "CROSS": "CROSS", "NATURAL": "NATURAL", "ON": "ON",
		"UNION": "UNION", "INTERSECT": "INTERSECT", "EXCEPT": "EXCEPT", "ALL": "ALL",
		"AND": "AND", "OR": "OR", "NOT": "NOT", "IS": "IS", "NULL": "NULL_P",
		"TRUE": "TRUE_P", "FALSE": "FALSE_P", "DISTINCT": "DISTINCT", "DOCUMENT": "DOCUMENT_P",
		"BETWEEN": "BETWEEN", "IN": "IN_P", "LIKE": "LIKE", "ILIKE": "ILIKE",
		"ANY": "ANY", "SOME": "SOME", "ARRAY": "ARRAY", "OPERATOR": "OPERATOR",
		"AT": "AT", "TIME": "TIME", "ZONE": "ZONE", "LOCAL": "LOCAL", "COLLATE": "COLLATE",
		"::": "TYPECAST", "<=": "LESS_EQUALS", ">=": "GREATER_EQUALS", "<>": "NOT_EQUALS",
	}
	words := strings.Fields(s)
	kinds := make([]string, len(words))
	for i, w := range words {
		up := strings.ToUpper(w)
		if k, ok := kw[up]; ok {
			kinds[i] = k
		} else if w == "@" || w == "#" {
			kinds[i] = "Op"
		} else if len(w) > 0 && w[0] >= '0' && w[0] <= '9' {
			kinds[i] = "ICONST"
		} else if len(w) > 0 && w[0] == '\'' {
			kinds[i] = "SCONST"
		} else if strings.ContainsRune("()[],.+-*/%^<>=", rune(w[0])) && len(w) == 1 {
			kinds[i] = w
		} else {
			kinds[i] = "IDENT"
		}
	}
	// Apply NOT -> NOT_LA lookahead
	for i := range kinds {
		if kinds[i] == "NOT" && i+1 < len(kinds) {
			switch kinds[i+1] {
			case "BETWEEN", "IN_P", "LIKE", "ILIKE":
				kinds[i] = "NOT_LA"
			}
		}
	}
	toks := make([]p.Token, len(words))
	for i, w := range words {
		toks[i] = p.Token{Kind: p.TokenKind(kinds[i]), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}}
	}
	return toks
}

func firstKind(n *astNode, kind string) *astNode {
	if string(n.env.Kind) == kind {
		return n
	}
	for _, c := range n.children {
		if r := firstKind(c, kind); r != nil {
			return r
		}
	}
	return nil
}

func allKind(n *astNode, kind string) []*astNode {
	var out []*astNode
	if string(n.env.Kind) == kind {
		out = append(out, n)
	}
	for _, c := range n.children {
		out = append(out, allKind(c, kind)...)
	}
	return out
}

func spanWords(n *astNode, words []string) string {
	return strings.Join(words[n.env.Span.Start:n.env.Span.End], " ")
}

func TestSynthSQLRuntime(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields {
				kids = append(kids, f.Nodes...)
			}
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) {
			return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*astNode, error) {
			return nil, fmt.Errorf("syntax error: %v", prob)
		},
	}
	g := p.Grammar{Start: "stmt", Rules: map[string]p.Rule{"stmt": Prosastmt()}}
	if err := ProsaRegisterRules(g.Rules); err != nil {
		t.Fatal(err)
	}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	parse := func(s string) (*astNode, bool) {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		full := err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
		return res, full
	}

	accept := []string{
		"SELECT 1 + 2 * ANY ( ARRAY [ 3 ] )",
		"SELECT 1 + 2 * ANY ( SELECT 3 )",
		"SELECT 1 * 2 ^ ANY ( ARRAY [ 3 ] )",
		"SELECT ( 1 + 2 ) * ANY ( ARRAY [ 3 ] )",
		"SELECT 1 + ANY ( ARRAY [ 2 ] ) * 3",
		"SELECT 1 OPERATOR ( pg_catalog . = ) ANY ( ARRAY [ 1 ] ) + 2",
		"SELECT 1 = ANY ( ARRAY [ 1 ] ) + 2",
		"SELECT 1 IN ( 2 ) BETWEEN 0 AND 3",
		"SELECT 1 NOT IN ( 2 ) BETWEEN 0 AND 3",
		"SELECT 1 IN ( 2 ) IN ( 3 )",
		"SELECT 1 IN ( 2 ) + 3",
		"SELECT 1 OPERATOR ( pg_catalog . + ) 2 * 3",
		"SELECT 1 BETWEEN 0 OPERATOR ( pg_catalog . + ) 1 AND 3",
		"SELECT 1 BETWEEN 0 IS DOCUMENT * 2 + 3 AND 10",
		"SELECT true BETWEEN false IS DISTINCT FROM true AND true",
		"SELECT 1 IS NULL * @ 2 + 3",
		"SELECT 1 IS NULL * 2 + 3",
		"SELECT 1 IS NULL - 2 - 3",
		"SELECT 1 IS NULL AT TIME ZONE 'a' AT TIME ZONE 'b'",
		"SELECT 1 IS NULL AT TIME ZONE ( 'a' AT TIME ZONE 'b' )",
		"SELECT 1 IS NULL + 2 IS NULL + NOT false",
		"SELECT 1 IS NULL = NOT false",
		"SELECT 1 = 2 IS NULL",
		"SELECT 1 = 2 BETWEEN 0 AND NOT false",
		"SELECT 1 IS DISTINCT FROM 2 = NOT false",
		"SELECT 1 BETWEEN ( 2 = NOT false ) AND 3",
		"UPDATE t SET x = 1",
		"UPDATE t SET set = 1",
		"UPDATE t AS a SET x = 1",
		"UPDATE t a SET x = 1",
		"UPDATE t AS set SET x = 1",
		"SELECT 1 FROM a JOIN b JOIN c ON b = c ON a = b",
		"SELECT 1 FROM a JOIN b ON a = b JOIN c ON b = c",
		"SELECT 1 UNION ALL SELECT 2 INTERSECT SELECT 3",
		"SELECT 1 UNION SELECT 2 EXCEPT SELECT 3",
		"( SELECT 1 UNION SELECT 2 ) INTERSECT SELECT 3",
	}
	for _, s := range accept {
		if _, ok := parse(s); !ok {
			t.Fatalf("expected ACCEPT for %q", s)
		}
	}

	reject := []string{
		"SELECT 1 = 2 = ANY ( ARRAY [ true ] )",
		"SELECT 1 BETWEEN 0 AND 2 LIKE ANY ( ARRAY [ 'a' ] )",
		"SELECT 1 LIKE 'a' LIKE ANY ( ARRAY [ 'b' ] )",
		"SELECT 1 BETWEEN 0 AND 2 IN ( 3 )",
		"SELECT 1 IS DISTINCT FROM 2 IS NULL",
		"SELECT 1 BETWEEN 0 AND 2 BETWEEN 0 AND 1",
		"SELECT NOT 1 BETWEEN 0 AND 2 BETWEEN 0 AND 1",
		"SELECT 1 BETWEEN 2 = NOT false AND 3",
		"UPDATE t SET SET x = 1",
		"SELECT 1 FROM a JOIN b",
		"SELECT 1 FROM a CROSS JOIN b ON a = b",
		"SELECT 1 UNION",
	}
	for _, s := range reject {
		if _, ok := parse(s); ok {
			t.Fatalf("expected REJECT for %q", s)
		}
	}

	// Verify exact CST grouping on mixed-tier quantified arithmetic, JOIN nesting, and UPDATE aliases!
	s1 := "SELECT 1 + 2 * ANY ( ARRAY [ 3 ] )"
	r1, _ := parse(s1)
	w1 := strings.Fields(s1)
	if n := firstKind(r1, "a_expr__T11_bin_pure"); n == nil || spanWords(n, w1) != "+ 2 * ANY ( ARRAY [ 3 ] )" {
		t.Fatalf("wrong quantified grouping for %q: got %v", s1, n)
	}

	sB := "SELECT 1 BETWEEN 0 IS DOCUMENT * 2 + 3 AND 10"
	rB, _ := parse(sB)
	wB := strings.Fields(sB)
	if n := firstKind(rB, "b_expr__t12_step"); n == nil || spanWords(n, wB) != "* 2" {
		t.Fatalf("wrong b_expr IS DOCUMENT * cut for %q: got %v", sB, n)
	}

	sJ := "SELECT 1 FROM a JOIN b JOIN c ON b = c ON a = b"
	rJ, _ := parse(sJ)
	wJ := strings.Fields(sJ)
	tails := allKind(rJ, "table_ref__join_tail")
	if len(tails) != 2 || spanWords(tails[0], wJ) != "JOIN b JOIN c ON b = c ON a = b" || spanWords(tails[1], wJ) != "JOIN c ON b = c" {
		t.Fatalf("wrong right-nested JOIN grouping: %d tails", len(tails))
	}

	for _, tc := range []struct{ sql, want string }{
		{"UPDATE t SET x = 1", "t"},
		{"UPDATE t SET set = 1", "t"},
		{"UPDATE t AS set SET x = 1", "t AS set"},
		{"UPDATE t a SET x = 1", "t a"},
	} {
		r, _ := parse(tc.sql)
		rel := firstKind(r, "relation_expr_opt_alias__before_SET")
		if rel == nil {
			rel = firstKind(r, "relation_expr_opt_alias")
		}
		if rel == nil || spanWords(rel, strings.Fields(tc.sql)) != tc.want {
			t.Fatalf("UPDATE %q: got rel=%v want %q", tc.sql, rel, tc.want)
		}
	}
}
`
	runGeneratedGoTest(t, "synthsql", res.Prosa, "stmt", res.Report.ExternalTokens, testSrc)
}

func TestUnsupportedThreeNodeCycleFailsDeterministically(t *testing.T) {
	const badY = `%token X
%%
a: b | X ;
b: c ;
c: a ;
%%
`
	g, err := Parse(badY)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"a"}, ChoicePolicy: "longest"})
	if err == nil || res.Report.Compilable {
		t.Fatalf("expected unsupported 3-node cycle to fail, got compilable=%v err=%v", res.Report.Compilable, err)
	}
	want := [][]string{{"a", "b", "c", "a"}}
	if !reflect.DeepEqual(res.Report.IndirectLeftRecursive, want) {
		t.Fatalf("indirectLeftRecursive = %v, want %v", res.Report.IndirectLeftRecursive, want)
	}
}

func TestTrailingListTailAtEOFRuntime(t *testing.T) {
	const ySrc = `%token ITEM
%%
top:
    entries ',' ITEM
    ;
entries:
    ITEM
    | entries ',' ITEM
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"top"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable || !strings.Contains(res.Prosa, "entries__plus") {
		t.Fatalf("expected trailing list rewrite into entries__plus:\n%s", res.Prosa)
	}

	testSrc := `package trailtail

import (
	"fmt"
	"strings"
	"testing"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type astNode struct {
	env      tree.Envelope
	children []*astNode
}
func (n *astNode) Info() tree.Envelope           { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }

type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words {
		toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}}
	}
	return toks
}

func TestTrailingListAtEOF(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields {
				kids = append(kids, f.Nodes...)
			}
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) {
			return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil
		},
		Error: func(_ string, prob p.Problem) (*astNode, error) {
			return nil, fmt.Errorf("syntax error: %v", prob)
		},
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	if err := ProsaRegisterRules(g.Rules); err != nil {
		t.Fatal(err)
	}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}

	if parse("ITEM") {
		t.Fatalf("single ITEM must be rejected")
	}
	for _, valid := range []string{
		"ITEM , ITEM",
		"ITEM , ITEM , ITEM",
		"ITEM , ITEM , ITEM , ITEM",
	} {
		if !parse(valid) {
			t.Fatalf("expected %q to parse completely", valid)
		}
	}
}
`
	runGeneratedGoTest(t, "trailtail", res.Prosa, "top", res.Report.ExternalTokens, testSrc)
}

func TestManifestInventoryReconciliationAndAugmentationOrderPreservation(t *testing.T) {
	// Four-production, six-alternative fixture with direct excludeRules,
	// direct excludeAlts, transitive exclusion, and an unreachable production.
	const ySrc = `%token A B C D DATA_P DATABASE
%%
root:
    keep
    | dropped
    ;
keep:
    A
    | B
    ;
dropped:
    C
    ;
orphan:
    D
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m, err := ParseSelectManifest([]byte(`{
		"roots": ["root"],
		"choicePolicy": "longest",
		"excludeRules": ["dropped"],
		"excludeAlts": {"keep": [1]}
	}`))
	if err != nil {
		t.Fatalf("ParseSelectManifest failed: %v", err)
	}
	res, err := Convert(g, ConvertOptions{Manifest: m})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	rep := res.Report
	if rep.TotalProductions != 4 || rep.TotalAlternatives != 6 {
		t.Fatalf("unexpected totals: %d prods / %d alts", rep.TotalProductions, rep.TotalAlternatives)
	}
	if len(rep.RetainedRules)+len(rep.ExcludedRules) != rep.TotalProductions {
		t.Fatalf("rule inventory mismatch: retained=%d excluded=%d total=%d", len(rep.RetainedRules), len(rep.ExcludedRules), rep.TotalProductions)
	}
	retainedAltTotal := 0
	for _, rr := range rep.RetainedRules {
		if len(rr.RetainedAlts) != len(rr.KeptAlts) {
			t.Fatalf("retainedAlts/keptAlts length mismatch for %s: %+v", rr.Rule, rr)
		}
		for _, ra := range rr.RetainedAlts {
			if ra.Line <= 0 {
				t.Fatalf("retained alt missing source line for %s: %+v", rr.Rule, ra)
			}
		}
		retainedAltTotal += len(rr.RetainedAlts)
	}
	if retainedAltTotal+len(rep.ExcludedAlts) != rep.TotalAlternatives {
		t.Fatalf("alt inventory mismatch: retained=%d excluded=%d total=%d\nretained=%+v\nexcluded=%+v",
			retainedAltTotal, len(rep.ExcludedAlts), rep.TotalAlternatives, rep.RetainedRules, rep.ExcludedAlts)
	}
	// Verify every excluded rule and alternative has exact expected line and reason.
	wantExclRules := map[string]string{
		"dropped": "manifest excludeRules",
		"orphan":  "unreachable from roots",
	}
	if len(rep.ExcludedRules) != len(wantExclRules) {
		t.Fatalf("unexpected excludedRules: %+v", rep.ExcludedRules)
	}
	for _, er := range rep.ExcludedRules {
		if wantExclRules[er.Rule] != er.Reason || er.Line != g.ByName[er.Rule].Line {
			t.Fatalf("unexpected excluded rule entry: %+v (orig line %d)", er, g.ByName[er.Rule].Line)
		}
	}
	wantExclAlts := map[string]string{
		"dropped[0]": "manifest excludeRules",
		"keep[1]":    "manifest excludeAlts",
		"orphan[0]":  "unreachable from roots",
		"root[1]":    "references excluded rule dropped",
	}
	if len(rep.ExcludedAlts) != len(wantExclAlts) {
		t.Fatalf("unexpected excludedAlts: %+v", rep.ExcludedAlts)
	}
	for _, ea := range rep.ExcludedAlts {
		key := fmt.Sprintf("%s[%d]", ea.Rule, ea.AltIndex)
		origLine := g.ByName[ea.Rule].Alternatives[ea.AltIndex].Line
		if wantExclAlts[key] != ea.Reason || ea.Line != origLine {
			t.Fatalf("unexpected excluded alt %s: got %+v, want reason %q line %d", key, ea, wantExclAlts[key], origLine)
		}
	}

	// Verify CategoryAugmentation preserves upstream .y order and line numbers (DATA_P before DATABASE).
	const augOrderY = `%token DATA_P DATABASE
%%
stmt:
    category_kw
    ;
category_kw:
    DATA_P
    | DATABASE
    ;
%%
`
	gAug, err := Parse(augOrderY)
	if err != nil {
		t.Fatal(err)
	}
	dbTok := "DATABASE"
	aug := &CategoryAugmentation{
		SourceName:  "test-categories",
		InputSHA256: SHA256Hex([]byte("test-categories")),
		RuleOrder:   []string{"category_kw"},
		RuleTokens: map[string][]AugmentedToken{
			"category_kw": {
				{Token: "DATA_P", Line: 2},
				{Token: dbTok, Line: 3},
			},
		},
	}
	mAug, err := ParseSelectManifest([]byte(`{"roots":["stmt"],"choicePolicy":"longest","excludeAlts":{"category_kw":[0]}}`))
	if err != nil {
		t.Fatal(err)
	}
	resAug, err := Convert(gAug, ConvertOptions{Augmentations: []*CategoryAugmentation{aug}, Manifest: mAug})
	if err != nil {
		t.Fatalf("Convert with Augmentations + excludeAlts failed: %v", err)
	}
	if strings.Contains(resAug.Prosa, "DATA_P") {
		t.Fatalf("excluded upstream alt 0 (DATA_P) still present in Prosa:\n%s", resAug.Prosa)
	}
	if !strings.Contains(resAug.Prosa, "DATABASE") {
		t.Fatalf("retained upstream alt 1 (DATABASE) missing from Prosa:\n%s", resAug.Prosa)
	}
	wantLine := gAug.ByName["category_kw"].Alternatives[0].Line
	if len(resAug.Report.ExcludedAlts) != 1 || resAug.Report.ExcludedAlts[0].Line != wantLine {
		t.Fatalf("expected DATA_P exclusion anchored to upstream line %d, got %+v", wantLine, resAug.Report.ExcludedAlts)
	}
}

func TestSyntheticRuleNameCollisionPreservesRecursionRuntime(t *testing.T) {
	t.Run("stratified-binary-scc-collision", func(t *testing.T) {
		const ySrc = `%token X Y
%left '+'
%%
outer:
    inner
    ;
inner:
    X
    | outer '+' outer
    ;
outer__tier_0_tail:
    Y
    ;
%%
`
		g, err := Parse(ySrc)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Convert(g, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest"})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if !res.Report.Compilable {
			t.Fatalf("expected compilable report: %+v", res.Report)
		}
		testSrc := `package scccoll
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestSCCCollision(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "outer", Rules: map[string]p.Rule{"outer": Prosaouter()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{"X", "X + X", "X + X + X"} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"X Y", "X + X Y", "Y"} {
		if parse(bad) { t.Fatalf("expected colliding token input %q to reject", bad) }
	}
}
`
		runGeneratedGoTest(t, "scccoll", res.Prosa, "outer", res.Report.ExternalTokens, testSrc)
	})

	t.Run("trailing-list-tail-collision", func(t *testing.T) {
		const ySrc = `%token ITEM Y
%%
top:
    entries ',' ITEM
    ;
entries:
    ITEM
    | entries ',' ITEM
    ;
entries__plus_tail:
    Y
    ;
%%
`
		g, err := Parse(ySrc)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Convert(g, ConvertOptions{Roots: []string{"top"}, ChoicePolicy: "longest"})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if !res.Report.Compilable {
			t.Fatalf("expected compilable report: %+v", res.Report)
		}
		testSrc := `package listcoll
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestListCollision(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{"ITEM , ITEM", "ITEM , ITEM , ITEM"} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"ITEM", "ITEM Y", "ITEM , ITEM Y"} {
		if parse(bad) { t.Fatalf("expected %q to reject", bad) }
	}
}
`
		runGeneratedGoTest(t, "listcoll", res.Prosa, "top", res.Report.ExternalTokens, testSrc)
	})
}

func TestManifestRejectsNonUpstreamAugmentedAltIndexAndReconcilesCoverage(t *testing.T) {
	const ySrc = `%token FIRST EXTRA
%%
top:
    category_kw
    ;
category_kw:
    FIRST
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	aug := &CategoryAugmentation{
		SourceName:  "test-categories",
		InputSHA256: SHA256Hex([]byte("test-categories-v1")),
		RuleOrder:   []string{"category_kw"},
		RuleTokens: map[string][]AugmentedToken{
			"category_kw": {
				{Token: "FIRST", Line: 2},
				{Token: "EXTRA", Line: 3},
			},
		},
	}

	// Out-of-range upstream index targeting augmentation-only alternative must fail.
	badManifest, err := ParseSelectManifest([]byte(`{
		"roots": ["top"],
		"choicePolicy": "longest",
		"excludeAlts": {"category_kw": [1]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(g, ConvertOptions{Augmentations: []*CategoryAugmentation{aug}, Manifest: badManifest}); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("expected out-of-range error for non-upstream excludeAlts index, got %v", err)
	}

	// Without the invalid exclusion, upstream totals reconcile strictly to g
	// while augmentation additions are accounted separately.
	goodManifest, err := ParseSelectManifest([]byte(`{
		"roots": ["top"],
		"choicePolicy": "longest"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Augmentations: []*CategoryAugmentation{aug}, Manifest: goodManifest})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	rep := res.Report
	if rep.TotalProductions != 2 || rep.TotalAlternatives != 2 {
		t.Fatalf("unexpected upstream totals: %d prods / %d alts", rep.TotalProductions, rep.TotalAlternatives)
	}
	if rep.ReachableProductions != 2 || rep.ReachableAlternatives != 2 {
		t.Fatalf("unexpected upstream reachable counts: %d prods / %d alts", rep.ReachableProductions, rep.ReachableAlternatives)
	}
	if rep.AddedProductions != 0 || rep.AddedAlternatives != 1 {
		t.Fatalf("expected addedProductions=0 addedAlternatives=1, got %d / %d", rep.AddedProductions, rep.AddedAlternatives)
	}
	if len(rep.Augmentations) != 1 || rep.Augmentations[0].AddedProductions != 0 || rep.Augmentations[0].AddedAlternatives != 1 || rep.Augmentations[0].InputSHA256 != aug.InputSHA256 {
		t.Fatalf("unexpected augmentations report: %+v", rep.Augmentations)
	}
	if len(rep.RetainedRules)+len(rep.ExcludedRules) != rep.TotalProductions {
		t.Fatalf("rule inventory mismatch: retained=%d excluded=%d total=%d", len(rep.RetainedRules), len(rep.ExcludedRules), rep.TotalProductions)
	}
	retainedAlts := 0
	for _, rr := range rep.RetainedRules {
		retainedAlts += len(rr.RetainedAlts)
	}
	if retainedAlts+len(rep.ExcludedAlts) != rep.TotalAlternatives {
		t.Fatalf("alt inventory mismatch: retained=%d excluded=%d total=%d", retainedAlts, len(rep.ExcludedAlts), rep.TotalAlternatives)
	}
	if !strings.Contains(res.Prosa, "FIRST") || !strings.Contains(res.Prosa, "EXTRA") {
		t.Fatalf("expected both FIRST and augmented EXTRA in Prosa:\n%s", res.Prosa)
	}
}

func TestSyntheticRuleDoesNotShadowDeclaredTokenRuntime(t *testing.T) {
	const ySrc = `%token X e__atom
%left '+'
%%
top:
    e
    | e__atom
    ;
e:
    X
    | e '+' e
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"top"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	foundAtomTok := false
	for _, tok := range res.Report.ExternalTokens {
		if tok == "e__atom" {
			foundAtomTok = true
			break
		}
	}
	if !foundAtomTok {
		t.Fatalf("declared token e__atom was shadowed; externalTokens=%v\n%s", res.Report.ExternalTokens, res.Prosa)
	}

	testSrc := `package tokcoll
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestTokenShadowing(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{"e__atom", "X", "X + X", "X + X + X"} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"e__atom + X", "X + e__atom"} {
		if parse(bad) { t.Fatalf("expected %q to reject", bad) }
	}
}
`
	runGeneratedGoTest(t, "tokcoll", res.Prosa, "top", res.Report.ExternalTokens, testSrc)
}

func TestAliasReductionScopedToConflictingCallSiteRuntime(t *testing.T) {
	const ySrc = `%token REL ID SET
%nonassoc SET
%right UMINUS
%%
update:
    alias SET ID
    ;
standalone:
    alias
    ;
alias:
    REL %prec UMINUS
    | REL ident
    ;
ident:
    SET
    | ID
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"update", "standalone"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.LoweredNonOpPrec) != 1 || res.Report.LoweredNonOpPrec[0].SynthesizedRule != "ident_except_SET" {
		t.Fatalf("unexpected report: %+v", res.Report)
	}
	entryProsa := res.Prosa + "\nnode top = update | standalone\n"
	testSrc := `package aliasscope
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestScopedAlias(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{"REL", "REL ID", "REL SET", "REL SET ID", "REL ID SET ID"} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	if parse("REL SET SET ID") {
		t.Fatalf("expected double-SET update to reject")
	}
}
`
	runGeneratedGoTest(t, "aliasscope", entryProsa, "top", res.Report.ExternalTokens, testSrc)
}

func TestRestrictedExprLowerPostfixArmRuntime(t *testing.T) {
	const ySrc = `%token ID MARK QUAL
%left MARK
%right QUAL
%%
e:
    ID
    | e MARK
    | e QUAL '.' e %prec QUAL
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	hasMark := false
	for _, tok := range res.Report.ExternalTokens {
		if tok == "MARK" {
			hasMark = true
			break
		}
	}
	if !hasMark {
		t.Fatalf("lower postfix token MARK was dropped; externalTokens=%v\n%s", res.Report.ExternalTokens, res.Prosa)
	}
	testSrc := `package restrpost
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestRestrictedPostfix(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "e", Rules: map[string]p.Rule{"e": Prosae()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{
		"ID",
		"ID MARK",
		"ID MARK MARK",
		"ID QUAL . ID",
		"ID QUAL . ID MARK",
		"ID MARK QUAL . ID",
		"ID QUAL . ID QUAL . ID",
	} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"MARK", "ID QUAL .", "QUAL . ID"} {
		if parse(bad) { t.Fatalf("expected %q to reject", bad) }
	}
}
`
	runGeneratedGoTest(t, "restrpost", res.Prosa, "e", res.Report.ExternalTokens, testSrc)
}

func TestAliasExclusionCacheDistinctDelimitersRuntime(t *testing.T) {
	const ySrc = `%token REL ID FOO-BAR FOO.BAR
%nonassoc FOO-BAR FOO.BAR
%right UMINUS
%%
top:
    first
    | second
    ;
first:
    alias FOO-BAR ID
    ;
second:
    alias FOO.BAR ID
    ;
alias:
    REL %prec UMINUS
    | REL ident
    ;
ident:
    FOO-BAR
    | FOO.BAR
    | ID
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"top"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.LoweredNonOpPrec) != 2 {
		t.Fatalf("expected 2 distinct lowered non-op prec entries, got %+v", res.Report.LoweredNonOpPrec)
	}
	seenExcl := map[string]bool{}
	for _, entry := range res.Report.LoweredNonOpPrec {
		for _, tok := range entry.ExcludedTokens {
			seenExcl[tok] = true
		}
	}
	if !seenExcl["FOO-BAR"] || !seenExcl["FOO.BAR"] {
		t.Fatalf("expected both FOO-BAR and FOO.BAR exclusions, got %+v", res.Report.LoweredNonOpPrec)
	}
	fooDash := res.Report.SanitizedNames["FOO-BAR"]
	fooDot := res.Report.SanitizedNames["FOO.BAR"]
	if fooDash == "" || fooDot == "" || fooDash == fooDot {
		t.Fatalf("expected distinct sanitized token names for FOO-BAR and FOO.BAR, got %+v", res.Report.SanitizedNames)
	}

	testSrc := strings.NewReplacer(
		"__FOO_DASH__", fooDash,
		"__FOO_DOT__", fooDot,
	).Replace(`package aliasdelim
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words {
		k := w
		switch w {
		case "FOO-BAR":
			k = "__FOO_DASH__"
		case "FOO.BAR":
			k = "__FOO_DOT__"
		}
		toks[i] = p.Token{Kind: p.TokenKind(k), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}}
	}
	return toks
}
func TestDistinctDelimiters(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{
		"REL FOO-BAR ID",
		"REL FOO.BAR ID",
		"REL FOO.BAR FOO-BAR ID",
		"REL FOO-BAR FOO.BAR ID",
		"REL ID FOO-BAR ID",
		"REL ID FOO.BAR ID",
	} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"REL FOO-BAR FOO-BAR ID", "REL FOO.BAR FOO.BAR ID"} {
		if parse(bad) { t.Fatalf("expected %q to reject", bad) }
	}
}
`)
	runGeneratedGoTest(t, "aliasdelim", res.Prosa, "top", res.Report.ExternalTokens, testSrc)
}

func TestRestrictedMixedTierPostfixReentryRuntime(t *testing.T) {
	const ySrc = `%token ID LOW MID QUAL
%left LOW
%left MID QUAL
%%
e:
    ID
    | e LOW
    | e MID
    | e QUAL '.' e %prec QUAL
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	testSrc := `package mixedreentry
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func firstKind(n *astNode, kind string) *astNode {
	if string(n.env.Kind) == kind { return n }
	for _, c := range n.children { if r := firstKind(c, kind); r != nil { return r } }
	return nil
}
func allKind(n *astNode, kind string) []*astNode {
	var out []*astNode
	if string(n.env.Kind) == kind { out = append(out, n) }
	for _, c := range n.children { out = append(out, allKind(c, kind)...) }
	return out
}
func TestMixedReentry(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "e", Rules: map[string]p.Rule{"e": Prosae()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) (*astNode, bool) {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return res, err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{
		"ID",
		"ID LOW",
		"ID MID",
		"ID QUAL . ID",
		"ID QUAL . ID MID",
		"ID LOW QUAL . ID",
		"ID LOW QUAL . ID MID",
		"ID LOW MID QUAL . ID",
		"ID MID QUAL . ID",
		"ID QUAL . ID LOW",
		"ID QUAL . ID MID LOW",
	} {
		if _, passed := parse(ok); !passed { t.Fatalf("expected %q to parse", ok) }
	}
	// Verify ID LOW is the left operand of QUAL . ID.
	s := "ID LOW QUAL . ID"
	words := strings.Fields(s)
	root, ok := parse(s)
	if !ok { t.Fatalf("failed to parse %q", s) }
	after := firstKind(root, "e__post_after_1")
	if after == nil || strings.Join(words[after.env.Span.Start:after.env.Span.End], " ") != "QUAL . ID" {
		t.Fatalf("expected ID LOW to group as left operand of QUAL . ID; after=%v", after)
	}
	// Verify equal-precedence %left postfix MID extends the completed infix
	// expression (step 0 = "QUAL . ID", step 1 = "MID") rather than binding into
	// QUAL's right operand, both directly and after re-entry from LOW.
	for _, input := range []string{"ID QUAL . ID MID", "ID LOW QUAL . ID MID"} {
		w := strings.Fields(input)
		r, passed := parse(input)
		if !passed { t.Fatalf("failed to parse %q", input) }
		steps := allKind(r, "e__tier_2_step")
		if len(steps) != 2 {
			t.Fatalf("%q: expected 2 e__tier_2_step nodes, got %d", input, len(steps))
		}
		got0 := strings.Join(w[steps[0].env.Span.Start:steps[0].env.Span.End], " ")
		got1 := strings.Join(w[steps[1].env.Span.Start:steps[1].env.Span.End], " ")
		if got0 != "QUAL . ID" || got1 != "MID" {
			t.Fatalf("%q: wrong step grouping: step0=%q step1=%q (want %q, %q)", input, got0, got1, "QUAL . ID", "MID")
		}
	}
}
`
	runGeneratedGoTest(t, "mixedreentry", res.Prosa, "e", res.Report.ExternalTokens, testSrc)
}

func TestParseSelectManifestTrailingDelimiters(t *testing.T) {
	if _, err := ParseSelectManifest([]byte("{\"roots\":[\"e\"]} \n\t ")); err != nil {
		t.Fatalf("valid manifest with trailing whitespace rejected: %v", err)
	}
	for _, bad := range []string{
		`{"roots":["e"]}]`,
		`{"roots":["e"]}}`,
		`{"roots":["e"]}{}`,
	} {
		if _, err := ParseSelectManifest([]byte(bad)); err == nil {
			t.Fatalf("malformed manifest %q should have been rejected", bad)
		}
	}
}

func TestPostfixReentryPreservesRightAssocInfixRuntime(t *testing.T) {
	const ySrc = `%token ID LOW MARK POW
%left LOW
%right POW
%%
e:
    ID
    | e low %prec LOW
    | e POW e
    ;
low:
    LOW MARK
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	testSrc := `package rightreentry
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func allKind(n *astNode, kind string) []*astNode {
	var out []*astNode
	if string(n.env.Kind) == kind { out = append(out, n) }
	for _, c := range n.children { out = append(out, allKind(c, kind)...) }
	return out
}
func allKindPrefix(n *astNode, prefix string) []*astNode {
	var out []*astNode
	if strings.HasPrefix(string(n.env.Kind), prefix) { out = append(out, n) }
	for _, c := range n.children { out = append(out, allKindPrefix(c, prefix)...) }
	return out
}
func TestRightAssocReentry(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "e", Rules: map[string]p.Rule{"e": Prosae()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) (*astNode, bool) {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return res, err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{
		"ID POW ID POW ID",
		"ID LOW MARK POW ID",
		"ID LOW MARK POW ID POW ID",
		"ID LOW MARK POW ID POW ID POW ID",
		"ID LOW MARK POW ID POW ID LOW MARK",
		"ID LOW MARK POW ID LOW MARK POW ID POW ID",
	} {
		if _, passed := parse(ok); !passed { t.Fatalf("expected %q to parse", ok) }
	}
	// Control: direct ID POW ID POW ID groups right as ID POW (ID POW ID).
	ctrlInput := "ID POW ID POW ID"
	ctrlWords := strings.Fields(ctrlInput)
	ctrlRoot, ok := parse(ctrlInput)
	if !ok { t.Fatalf("failed to parse %q", ctrlInput) }
	ctrlInfixes := allKindPrefix(ctrlRoot, "e_Infix_")
	if len(ctrlInfixes) != 2 {
		t.Fatalf("%q: expected 2 right-assoc infix nodes, got %d", ctrlInput, len(ctrlInfixes))
	}
	if got := strings.Join(ctrlWords[ctrlInfixes[1].env.Span.Start:ctrlInfixes[1].env.Span.End], " "); got != "ID POW ID" || ctrlInfixes[1].env.Span.Start != 2 || ctrlInfixes[1].env.Span.End != 5 {
		t.Fatalf("%q: expected inner right-assoc infix span [2,5) %q, got [%d,%d) %q", ctrlInput, "ID POW ID", ctrlInfixes[1].env.Span.Start, ctrlInfixes[1].env.Span.End, got)
	}
	// Postfix re-entry: ID LOW MARK POW ID POW ID must group as
	// (ID LOW MARK) POW (ID POW ID) — a single e__t2_step spanning [3,7) whose
	// right-hand expr core holds the inner right-assoc POW spanning [4,7).
	reentryInput := "ID LOW MARK POW ID POW ID"
	words := strings.Fields(reentryInput)
	root, ok := parse(reentryInput)
	if !ok { t.Fatalf("failed to parse %q", reentryInput) }
	steps := allKind(root, "e__t2_step")
	if len(steps) != 1 {
		t.Fatalf("%q: expected exactly 1 e__t2_step node (right-assoc), got %d", reentryInput, len(steps))
	}
	step := steps[0]
	if step.env.Span.Start != 3 || step.env.Span.End != 7 {
		t.Fatalf("%q: expected e__t2_step span [3,7) %q, got [%d,%d) %q", reentryInput, "POW ID POW ID", step.env.Span.Start, step.env.Span.End, strings.Join(words[step.env.Span.Start:step.env.Span.End], " "))
	}
	innerInfixes := allKindPrefix(step, "e_Infix_")
	if len(innerInfixes) != 1 || innerInfixes[0].env.Span.Start != 4 || innerInfixes[0].env.Span.End != 7 {
		t.Fatalf("%q: expected 1 inner POW infix spanning [4,7) inside e__t2_step, got %+v", reentryInput, innerInfixes)
	}
	// 3-way chain: ID LOW MARK POW ID POW ID POW ID must still produce 1 step [3,9)
	// with nested right-assoc infixes [4,9) and [6,9).
	chainInput := "ID LOW MARK POW ID POW ID POW ID"
	chainRoot, ok := parse(chainInput)
	if !ok { t.Fatalf("failed to parse %q", chainInput) }
	chainSteps := allKind(chainRoot, "e__t2_step")
	if len(chainSteps) != 1 || chainSteps[0].env.Span.Start != 3 || chainSteps[0].env.Span.End != 9 {
		t.Fatalf("%q: expected 1 e__t2_step spanning [3,9), got %d", chainInput, len(chainSteps))
	}
	chainInfixes := allKindPrefix(chainSteps[0], "e_Infix_")
	if len(chainInfixes) != 2 || chainInfixes[0].env.Span.Start != 4 || chainInfixes[0].env.Span.End != 9 || chainInfixes[1].env.Span.Start != 6 || chainInfixes[1].env.Span.End != 9 {
		t.Fatalf("%q: expected nested right-assoc infixes [4,9) and [6,9), got %+v", chainInput, chainInfixes)
	}
}
`
	runGeneratedGoTest(t, "rightreentry", res.Prosa, "e", res.Report.ExternalTokens, testSrc)
}

func TestSplitShiftVsRulePrecedenceRejected(t *testing.T) {
	// Split precedence: leading shift token LOW (level 1) disagrees with
	// Bison's default reduction precedence MARK (last terminal, level 3).
	// Must fail closed (leave rule unlowered / Compilable: false) rather than
	// silently misgrouping ID LOW MARK ID TIMES ID.
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "last-terminal-higher-than-first",
			src: `%token ID LOW MARK TIMES
%left LOW
%left TIMES
%left MARK
%%
e:
    ID
    | e LOW MARK e
    | e TIMES e
    ;
%%
`,
		},
		{
			name: "last-terminal-undeclared",
			src: `%token ID LOW MARK TIMES
%left LOW
%left TIMES
%%
e:
    ID
    | e LOW MARK e
    | e TIMES e
    ;
%%
`,
		},
		{
			name: "explicit-prec-disagrees-with-shift-token",
			src: `%token ID LOW MARK TIMES
%left LOW
%left TIMES
%left MARK
%%
e:
    ID
    | e LOW MARK e %prec MARK
    | e TIMES e
    ;
%%
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"}); err == nil {
				t.Fatalf("expected Convert to fail on split-precedence grammar %q", tc.name)
			}
			res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest", ReportOnly: true})
			if err != nil {
				t.Fatalf("Convert(ReportOnly) returned unexpected error: %v", err)
			}
			if res.Report.Compilable {
				t.Fatalf("expected split-precedence grammar %q to be rejected (Compilable=false), but got Compilable=true", tc.name)
			}
			if len(res.Report.LoweredPrecRules) != 0 {
				t.Fatalf("expected no lowered precedence rules for %q, got %+v", tc.name, res.Report.LoweredPrecRules)
			}
		})
	}

	// Control: when shift token and rule precedence agree (%prec LOW or
	// character-literal %prec '-'), lowering succeeds.
	controls := []struct {
		name string
		src  string
	}{
		{
			name: "explicit-prec-matches-shift-token",
			src: `%token ID LOW MARK TIMES
%left LOW
%left TIMES
%left MARK
%%
e:
    ID
    | e LOW MARK e %prec LOW
    | e TIMES e
    ;
%%
`,
		},
		{
			name: "char-literal-explicit-prec",
			src: `%token ID
%left '+' '-'
%%
e:
    ID
    | '-' e %prec '-'
    | e '+' e
    ;
%%
`,
		},
	}
	for _, tc := range controls {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
			if err != nil {
				t.Fatalf("Convert failed on matched-precedence control %q: %v", tc.name, err)
			}
			if !res.Report.Compilable || len(res.Report.LoweredPrecRules) != 1 {
				t.Fatalf("expected matched-precedence control %q to compile with 1 lowered rule, got %+v", tc.name, res.Report)
			}
		})
	}
}

func TestFullShiftPrecMultiTokenPrefixPreservedRuntime(t *testing.T) {
	const ySrc = `%token ID NOT CMP PLUS PREFIX MARK
%right NOT
%nonassoc CMP
%left PLUS
%left PREFIX
%%
e:
    ID
    | NOT e
    | PREFIX MARK e %prec PREFIX
    | e CMP e
    | e PLUS e
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	hasMark := false
	for _, tok := range res.Report.ExternalTokens {
		if tok == "MARK" {
			hasMark = true
			break
		}
	}
	if !hasMark {
		t.Fatalf("expected MARK token to be preserved in ExternalTokens; got %v\n%s", res.Report.ExternalTokens, res.Prosa)
	}
	testSrc := `package multitokpref
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func firstKind(n *astNode, kind string) *astNode {
	if string(n.env.Kind) == kind { return n }
	for _, c := range n.children { if r := firstKind(c, kind); r != nil { return r } }
	return nil
}
func TestMultiTokPrefix(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "e", Rules: map[string]p.Rule{"e": Prosae()}}
	if err := ProsaRegisterRules(g.Rules); err != nil { t.Fatal(err) }
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) (*astNode, bool) {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return res, err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{
		"PREFIX MARK ID",
		"PREFIX MARK PREFIX MARK ID",
		"PREFIX MARK ID PLUS ID",
		"ID PLUS PREFIX MARK ID",
		"NOT PREFIX MARK ID",
		"PREFIX MARK NOT ID",
		"PREFIX MARK ID CMP ID",
	} {
		if _, passed := parse(ok); !passed { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{
		"PREFIX ID",
		"PREFIX MARK",
		"MARK ID",
		"PREFIX ID PLUS ID",
	} {
		if _, passed := parse(bad); passed { t.Fatalf("expected %q to reject", bad) }
	}
	// Verify PREFIX MARK binds tighter than PLUS: (PREFIX MARK ID) PLUS ID.
	input := "PREFIX MARK ID PLUS ID"
	words := strings.Fields(input)
	root, ok := parse(input)
	if !ok { t.Fatalf("failed to parse %q", input) }
	pref := firstKind(root, "e__op_prefix_pure")
	if pref == nil || pref.env.Span.Start != 0 || pref.env.Span.End != 3 {
		t.Fatalf("%q: expected e__op_prefix_pure span [0,3) %q, got %+v", input, "PREFIX MARK ID", pref)
	}
	tail := firstKind(root, "e__T3_tail_rhs")
	if tail == nil || strings.Join(words[tail.env.Span.Start:tail.env.Span.End], " ") != "PLUS ID" {
		t.Fatalf("%q: expected PLUS tail %q, got %+v", input, "PLUS ID", tail)
	}
}
`
	runGeneratedGoTest(t, "multitokpref", res.Prosa, "e", res.Report.ExternalTokens, testSrc)
}

func TestLeftAssocPrefixReducesBeforeEqualTierInfixRuntime(t *testing.T) {
	const ySrc = `%token ID PREFIX PLUS TIMES
%left PREFIX PLUS
%left TIMES
%%
e:
    ID
    | PREFIX e
    | e PLUS e
    | e TIMES e
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.LoweredPrecRules) != 1 {
		t.Fatalf("expected compilable simple-expr lowering: %+v", res.Report)
	}
	testSrc := `package leftprefix
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func allKindPrefix(n *astNode, prefix string) []*astNode {
	var out []*astNode
	if strings.HasPrefix(string(n.env.Kind), prefix) { out = append(out, n) }
	for _, c := range n.children { out = append(out, allKindPrefix(c, prefix)...) }
	return out
}
func TestLeftPrefixTree(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "e", Rules: map[string]p.Rule{"e": Prosae()}}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) (*astNode, bool) {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return res, err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	// Equal-tier %left PREFIX and PLUS: Bison reduces (PREFIX ID) before PLUS.
	r1, ok := parse("PREFIX ID PLUS ID")
	if !ok { t.Fatal("failed to parse PREFIX ID PLUS ID") }
	infixes := allKindPrefix(r1, "e_Infix_")
	prefixes := allKindPrefix(r1, "e_Prefix_")
	if len(infixes) != 1 || infixes[0].env.Span.Start != 0 || infixes[0].env.Span.End != 4 {
		t.Fatalf("expected outer PLUS infix [0,4), got %+v", infixes)
	}
	if len(prefixes) != 1 || prefixes[0].env.Span.Start != 0 || prefixes[0].env.Span.End != 2 {
		t.Fatalf("expected left-child PREFIX [0,2), got %+v", prefixes)
	}
	// Stacked %left prefix before equal-tier PLUS: (PREFIX (PREFIX ID)) PLUS ID.
	r2, ok := parse("PREFIX PREFIX ID PLUS ID")
	if !ok { t.Fatal("failed to parse PREFIX PREFIX ID PLUS ID") }
	inf2 := allKindPrefix(r2, "e_Infix_")
	pref2 := allKindPrefix(r2, "e_Prefix_")
	if len(inf2) != 1 || inf2[0].env.Span.Start != 0 || inf2[0].env.Span.End != 5 {
		t.Fatalf("expected outer PLUS [0,5), got %+v", inf2)
	}
	if len(pref2) != 2 || pref2[0].env.Span.Start != 0 || pref2[0].env.Span.End != 3 || pref2[1].env.Span.Start != 1 || pref2[1].env.Span.End != 3 {
		t.Fatalf("expected nested PREFIX [0,3) and [1,3), got %+v", pref2)
	}
	// Tighter TIMES binds inside PREFIX, equal-tier PLUS stays outside:
	// (PREFIX (ID TIMES ID)) PLUS ID.
	r3, ok := parse("PREFIX ID TIMES ID PLUS ID")
	if !ok { t.Fatal("failed to parse PREFIX ID TIMES ID PLUS ID") }
	inf3 := allKindPrefix(r3, "e_Infix_")
	pref3 := allKindPrefix(r3, "e_Prefix_")
	if len(inf3) != 2 || inf3[0].env.Span.Start != 0 || inf3[0].env.Span.End != 6 || inf3[1].env.Span.Start != 1 || inf3[1].env.Span.End != 4 {
		t.Fatalf("expected outer PLUS [0,6) and inner TIMES [1,4), got %+v", inf3)
	}
	if len(pref3) != 1 || pref3[0].env.Span.Start != 0 || pref3[0].env.Span.End != 4 {
		t.Fatalf("expected PREFIX [0,4), got %+v", pref3)
	}
	// Prefix on RHS of equal-tier PLUS: ID PLUS (PREFIX ID).
	r4, ok := parse("ID PLUS PREFIX ID")
	if !ok { t.Fatal("failed to parse ID PLUS PREFIX ID") }
	inf4 := allKindPrefix(r4, "e_Infix_")
	pref4 := allKindPrefix(r4, "e_Prefix_")
	if len(inf4) != 1 || inf4[0].env.Span.Start != 0 || inf4[0].env.Span.End != 4 {
		t.Fatalf("expected outer PLUS [0,4), got %+v", inf4)
	}
	if len(pref4) != 1 || pref4[0].env.Span.Start != 2 || pref4[0].env.Span.End != 4 {
		t.Fatalf("expected right-child PREFIX [2,4), got %+v", pref4)
	}
}
`
	runGeneratedGoTest(t, "leftprefix", res.Prosa, "e", res.Report.ExternalTokens, testSrc)
}

func TestRestrictedNonAssocPrefixConflictRejected(t *testing.T) {
	// %nonassoc prefix sharing a tier with %nonassoc infix/postfix selects
	// restricted lowering because of e POST; must fail closed rather than
	// silently accepting NEG ID PLUS ID (which is a Bison syntax error).
	const badSrc = `%token ID NEG PLUS POST TIMES
%nonassoc NEG PLUS POST
%left TIMES
%%
e:
    ID
    | NEG e
    | e PLUS e
    | e POST
    | e TIMES e
    ;
%%
`
	g, err := Parse(badSrc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"}); err == nil {
		t.Fatal("expected Convert to reject restricted %nonassoc prefix/infix conflict")
	}
	rep, err := Convert(g, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest", ReportOnly: true})
	if err != nil {
		t.Fatalf("Convert(ReportOnly) unexpected error: %v", err)
	}
	if rep.Report.Compilable || len(rep.Report.LoweredPrecRules) != 0 {
		t.Fatalf("expected Compilable=false and 0 lowered rules, got %+v", rep.Report)
	}

	// Control: %right NEG above %left TIMES with %nonassoc PLUS POST compiles cleanly.
	const okSrc = `%token ID NEG PLUS POST TIMES
%nonassoc PLUS POST
%left TIMES
%right NEG
%%
e:
    ID
    | NEG e
    | e PLUS e
    | e POST
    | e TIMES e
    ;
%%
`
	gOK, err := Parse(okSrc)
	if err != nil {
		t.Fatal(err)
	}
	resOK, err := Convert(gOK, ConvertOptions{Roots: []string{"e"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed on tighter-TIMES control: %v", err)
	}
	if !resOK.Report.Compilable || len(resOK.Report.LoweredPrecRules) != 1 {
		t.Fatalf("expected control to compile with 1 lowered rule, got %+v", resOK.Report)
	}
}

func TestMutualBinarySCCSplitPrecedenceRejected(t *testing.T) {
	// Mutual binary SCC with split shift (ADD, lvl 1) vs reduction (%prec HIGH, lvl 3)
	// must fail closed on both innerBase and outerBase shapes (and must not fall
	// through into bracketed-join lowering).
	badCases := []struct {
		name string
		src  string
	}{
		{
			name: "inner-base-split-prec",
			src: `%token ID ADD TIMES HIGH
%left ADD
%left TIMES
%left HIGH
%%
outer:
    inner
    ;
inner:
    ID
    | outer ADD outer %prec HIGH
    | outer TIMES outer
    ;
%%
`,
		},
		{
			name: "outer-base-split-prec",
			src: `%token ID ADD TIMES HIGH
%left ADD
%left TIMES
%left HIGH
%%
outer:
    inner
    | ID
    ;
inner:
    outer ADD outer %prec HIGH
    | outer TIMES outer
    ;
%%
`,
		},
		{
			name: "nonterminal-wrapped-split-prec",
			src: `%token ID ADD TIMES HIGH
%left ADD
%left TIMES
%left HIGH
%%
outer:
    inner
    ;
inner:
    ID
    | outer op outer %prec HIGH
    | outer TIMES outer
    ;
op:
    ADD
    ;
%%
`,
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Convert(g, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest"}); err == nil {
				t.Fatalf("expected Convert to reject split-precedence SCC %q", tc.name)
			}
			rep, err := Convert(g, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest", ReportOnly: true})
			if err != nil {
				t.Fatalf("Convert(ReportOnly) unexpected error: %v", err)
			}
			if rep.Report.Compilable || len(rep.Report.LoweredSCCs) != 0 {
				t.Fatalf("expected Compilable=false and 0 lowered SCCs for %q, got %+v", tc.name, rep.Report)
			}
		})
	}

	// Control: matched shift and reduction precedence lowers cleanly.
	const okSrc = `%token ID ADD TIMES HIGH
%left ADD
%left TIMES
%left HIGH
%%
outer:
    inner
    ;
inner:
    ID
    | outer ADD outer %prec ADD
    | outer TIMES outer
    ;
%%
`
	gOK, err := Parse(okSrc)
	if err != nil {
		t.Fatal(err)
	}
	resOK, err := Convert(gOK, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed on matched-precedence SCC control: %v", err)
	}
	if !resOK.Report.Compilable || len(resOK.Report.LoweredSCCs) != 1 {
		t.Fatalf("expected matched-precedence SCC control to compile with 1 lowered SCC, got %+v", resOK.Report)
	}
}

func TestBracketedJoinFallbackRejectsRightAssocAndLowerUnbracketed(t *testing.T) {
	badCases := []struct {
		name string
		src  string
	}{
		{
			name: "right-assoc-pow-with-delimited-join",
			src: `%token ID POW JOIN ON
%right POW
%left JOIN
%%
outer:
    ID
    | inner
    ;
inner:
    outer POW outer
    | outer JOIN outer ON ID
    ;
%%
`,
		},
		{
			name: "lower-left-unbracketed-with-higher-delimited-join",
			src: `%token ID POW JOIN ON
%left POW
%left JOIN
%%
outer:
    ID
    | inner
    ;
inner:
    outer POW outer
    | outer JOIN outer ON ID
    ;
%%
`,
		},
		{
			name: "shared-prefix-unbracketed-and-qualified-join",
			src: `%token ID QUAL JOIN
%left QUAL
%left JOIN
%%
outer:
    ID
    | inner
    ;
inner:
    outer JOIN outer
    | outer JOIN outer QUAL
    ;
%%
`,
		},
		{
			name: "shared-prefix-two-qualified-joins",
			src: `%token ID QUAL END JOIN
%left END
%left QUAL
%%
outer:
    ID
    | inner
    ;
inner:
    outer JOIN outer QUAL
    | outer JOIN outer QUAL END
    ;
%%
`,
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Convert(g, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest"}); err == nil {
				t.Fatalf("expected Convert to reject unsupported mixed JOIN SCC %q", tc.name)
			}
			rep, err := Convert(g, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest", ReportOnly: true})
			if err != nil {
				t.Fatalf("Convert(ReportOnly) unexpected error: %v", err)
			}
			if rep.Report.Compilable || len(rep.Report.LoweredSCCs) != 0 {
				t.Fatalf("expected Compilable=false and 0 lowered SCCs for %q, got %+v", tc.name, rep.Report)
			}
		})
	}

	// Control: PostgreSQL-style %left JOIN/CROSS same-tier SCC compiles cleanly.
	const okSrc = `%token ID CROSS JOIN ON
%left JOIN CROSS
%%
outer:
    ID
    | inner
    ;
inner:
    outer CROSS JOIN outer
    | outer JOIN outer ON ID
    ;
%%
`
	gOK, err := Parse(okSrc)
	if err != nil {
		t.Fatal(err)
	}
	resOK, err := Convert(gOK, ConvertOptions{Roots: []string{"outer"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed on PostgreSQL-style JOIN control: %v", err)
	}
	if !resOK.Report.Compilable || len(resOK.Report.LoweredSCCs) != 1 || resOK.Report.LoweredSCCs[0].Kind != "bracketed-join" {
		t.Fatalf("expected bracketed-join control to compile, got %+v", resOK.Report)
	}
}

func TestEqualTierLeftAssocAliasDelimiterRuntime(t *testing.T) {
	const ySrc = `%token REL ID LOW SAME PREC
%left LOW
%left SAME PREC
%%
top:
    alias LOW ID
    | alias SAME ID
    ;
alias:
    REL %prec PREC
    | REL ident
    ;
ident:
    LOW
    | SAME
    | ID
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"top"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %+v", res.Report)
	}
	if len(res.Report.UnfactoredNonOpPrec) != 0 {
		t.Fatalf("expected no unfactored %%prec, got %+v", res.Report.UnfactoredNonOpPrec)
	}
	testSrc := `package equalalias
import (
	"fmt"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)
type astNode struct { env tree.Envelope; children []*astNode }
func (n *astNode) Info() tree.Envelope { return n.env }
func (n *astNode) Child(i int) (tree.Node, bool) { if i < 0 || i >= len(n.children) { return nil, false }; return n.children[i], true }
type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "t", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) { return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil }
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}
func lex(s string) []p.Token {
	words := strings.Fields(s)
	toks := make([]p.Token, len(words))
	for i, w := range words { toks[i] = p.Token{Kind: p.TokenKind(w), Text: w, Span: tree.Span{Source: "t", Start: i, End: i + 1}} }
	return toks
}
func TestEqualTierAlias(t *testing.T) {
	builders := p.Builders[*astNode]{
		Node: func(b p.Build[*astNode]) (*astNode, error) {
			var kids []*astNode
			for _, f := range b.Fields { kids = append(kids, f.Nodes...) }
			return &astNode{env: tree.NewEnvelope(b.Kind, b.Span), children: kids}, nil
		},
		File: func(sp tree.Span, kids []*astNode, _ []p.Trivia) (*astNode, error) { return &astNode{env: tree.NewEnvelope("$file", sp), children: kids}, nil },
		Error: func(_ string, prob p.Problem) (*astNode, error) { return nil, fmt.Errorf("%v", prob) },
	}
	g := p.Grammar{Start: "top", Rules: map[string]p.Rule{"top": Prosatop()}}
	engine, err := p.Configure(g, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	parse := func(s string) bool {
		toks := lex(s)
		res, status, err := engine.Start(&tokSrc{toks}, "").Run()
		return err == nil && status == p.Done && res != nil && res.Info().Span.End == len(toks)
	}
	for _, ok := range []string{"REL LOW ID", "REL SAME ID", "REL ID LOW ID", "REL ID SAME ID"} {
		if !parse(ok) { t.Fatalf("expected %q to parse", ok) }
	}
	for _, bad := range []string{"REL LOW LOW ID", "REL SAME SAME ID"} {
		if parse(bad) { t.Fatalf("expected %q to reject", bad) }
	}
}
`
	runGeneratedGoTest(t, "equalalias", res.Prosa, "top", res.Report.ExternalTokens, testSrc)
}
