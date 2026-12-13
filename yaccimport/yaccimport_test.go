package yaccimport

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
	"github.com/xiam/prosa/yaccimport/internal/testutil"
)

const syntheticGrammar = `%{
#include <stdio.h>
/* Prologue with tricky strings "%%" and braces { } */
static const char *sep = "%%";
%}

%union {
    int ival;
    char *sval;
}

%token <sval> IDENT SCONST
%token <ival> ICONST
%token BEGIN_P COMMIT ROLLBACK WORK TRANSACTION MODE_PLPGSQL
%token <sval> token node skip

%left OR
%left AND
%nonassoc '=' '<' '>'
%left '+' '-'
%right UMINUS

%start parse_toplevel

%%

parse_toplevel:
    toplevel_stmt
    | MODE_PLPGSQL mode_only_rule
    ;

mode_only_rule:
    IDENT
    ;

toplevel_stmt:
    stmt_list ';'
    | empty_prefix_list ';'
    | sep_empty_list ';'
    | opt_pair ';'
    | tx_stmt
    ;

/* Direct left-recursive list variants */
stmt_list:
    stmt_item
        { $$ = list_make1($1); /* nested { block } and "}" string */ }
    | stmt_list ',' stmt_item
        {
            if (1) {
                const char *s = "';'|\"}\"";
                (void)s;
            }
            $$ = lappend($1, $3);
        }
    ;

stmt_item:
    IDENT
    | IDENT ':' ICONST
    | word_seq
    | always_empty SCONST
    | node
    ;

word_seq:
    IDENT
    | word_seq IDENT
    ;

empty_prefix_list:
    /*EMPTY*/
    | empty_prefix_list ICONST
    ;

sep_empty_list:
    %empty
    | sep_empty_list '|' IDENT
    ;

opt_a:
    /*EMPTY*/
    | WORK
    ;

opt_b:
    /*EMPTY*/
    | TRANSACTION
    ;

opt_pair:
    opt_a opt_b
    ;

always_empty:
    /*EMPTY*/
    ;

/* Reserved Prosa keyword collision test (including collision with node_rule) */
node:
    token skip node_rule
    ;

node_rule:
    SCONST
    ;

tx_stmt:
    BEGIN_P opt_a
    | COMMIT opt_b
    | ROLLBACK opt_a
    ;

/* Expression and indirect cycles (unreachable from tx_stmt/toplevel_stmt) */
expr_root:
    a_expr
    | select_clause
    ;

a_expr:
    ICONST
    | a_expr '+' a_expr
    | '-' a_expr %prec UMINUS
    | '(' a_expr ')'
    ;

select_clause:
    simple_select
    | '(' select_clause ')'
    ;

simple_select:
    IDENT
    | select_clause OR select_clause
    ;

nullable_self:
    opt_a nullable_self
    | IDENT
    ;

%%

/* Epilogue C code ignored cleanly */
int helper(void) { return 0; }
`

func TestParseSyntheticBison(t *testing.T) {
	g, err := Parse(syntheticGrammar)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if g.Start != "parse_toplevel" {
		t.Fatalf("expected start parse_toplevel, got %q", g.Start)
	}
	if len(g.Tokens) != 12 {
		t.Fatalf("expected 12 token decls, got %d: %#v", len(g.Tokens), g.Tokens)
	}
	if g.Tokens[0].Name != "IDENT" || g.Tokens[0].Type != "sval" {
		t.Fatalf("unexpected first token: %#v", g.Tokens[0])
	}
	if len(g.Precedence) != 5 {
		t.Fatalf("expected 5 precedence tiers, got %d", len(g.Precedence))
	}
	if g.Precedence[0].Level != 1 || g.Precedence[0].Assoc != PrecLeft || g.Precedence[0].Symbols[0].Name != "OR" {
		t.Fatalf("unexpected tier 1: %#v", g.Precedence[0])
	}
	if g.Precedence[2].Assoc != PrecNonAssoc || len(g.Precedence[2].Symbols) != 3 || !g.Precedence[2].Symbols[0].IsLiteral {
		t.Fatalf("unexpected tier 3: %#v", g.Precedence[2])
	}
	if g.Precedence[4].Assoc != PrecRight || g.Precedence[4].Symbols[0].Name != "UMINUS" {
		t.Fatalf("unexpected tier 5: %#v", g.Precedence[4])
	}
	aExpr := g.ByName["a_expr"]
	if aExpr == nil || len(aExpr.Alternatives) != 4 {
		t.Fatalf("unexpected a_expr: %#v", aExpr)
	}
	if aExpr.Alternatives[2].Prec != "UMINUS" {
		t.Fatalf("expected %%prec UMINUS on a_expr alt 2, got %#v", aExpr.Alternatives[2])
	}
	// Verify char literal ';' did not terminate toplevel_stmt early.
	top := g.ByName["toplevel_stmt"]
	if top == nil || len(top.Alternatives) != 5 {
		t.Fatalf("expected 5 alternatives on toplevel_stmt, got %#v", top)
	}
	if len(top.Alternatives[0].Symbols) != 2 || !top.Alternatives[0].Symbols[1].IsLiteral || top.Alternatives[0].Symbols[1].Name != ";" {
		t.Fatalf("expected ';' literal in toplevel_stmt, got %#v", top.Alternatives[0].Symbols)
	}
	// Verify char literal '|' did not split sep_empty_list alternative.
	sepEmpty := g.ByName["sep_empty_list"]
	if sepEmpty == nil || len(sepEmpty.Alternatives) != 2 || len(sepEmpty.Alternatives[1].Symbols) != 3 || !sepEmpty.Alternatives[1].Symbols[1].IsLiteral || sepEmpty.Alternatives[1].Symbols[1].Name != "|" {
		t.Fatalf("unexpected sep_empty_list: %#v", sepEmpty)
	}
}

func TestParseErrorsAndSHA256(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{"missing-sep", "%token A\n", "missing '%%'"},
		{"no-rules", "%token A\n%%\n%%\n", "no productions"},
		{"unterminated-prologue", "%{\nint x;\n%%\na: A;\n", "unterminated %{"},
		{"unterminated-comment", "%%\n/* open\na: A;\n", "unterminated block comment"},
		{"unterminated-action", "%%\na: A { if (1) { ;\n", "unterminated C action"},
		{"missing-colon", "%%\na A ;\n", "expected ':'"},
		{"empty-char", "%%\na: '' ;\n", "empty character literal"},
		{"unsupported-escape", "%%\na: '\\q' ;\n", "unsupported escape sequence"},
		{"invalid-hex-escape", "%%\na: '\\x' ;\n", "invalid hex escape"},
		{"octal-out-of-range", "%%\na: '\\777' ;\n", "octal escape out of range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.src); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q, got %v", tc.want, err)
			}
		})
	}

	data := []byte("hello bison")
	hexDigest := SHA256Hex(data)
	if err := VerifySHA256(data, hexDigest); err != nil {
		t.Fatal(err)
	}
	if err := VerifySHA256(data, "sha256:"+strings.ToUpper(hexDigest)); err != nil {
		t.Fatal(err)
	}
	if err := VerifySHA256(data, strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected mismatch, got %v", err)
	}
	if err := VerifySHA256(data, "not-a-hash"); err == nil || !strings.Contains(err.Error(), "invalid sha256") {
		t.Fatalf("expected invalid digest error, got %v", err)
	}
}

func TestConvertDesugaringSanitizationAndFragmentsCompile(t *testing.T) {
	g, err := Parse(syntheticGrammar)
	if err != nil {
		t.Fatal(err)
	}

	res, err := Convert(g, ConvertOptions{Roots: []string{"toplevel_stmt"}})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !res.Report.Compilable {
		t.Fatalf("expected compilable report: %#v", res.Report)
	}
	// MODE_PLPGSQL / mode_only_rule / expr_root must be excluded from closure.
	for _, excluded := range []string{"parse_toplevel", "mode_only_rule", "expr_root", "a_expr", "select_clause"} {
		if strings.Contains(res.Prosa, excluded) {
			t.Fatalf("unreachable symbol %s leaked into emitted Prosa:\n%s", excluded, res.Prosa)
		}
	}
	wantLists := []string{"empty_prefix_list", "sep_empty_list", "stmt_list", "word_seq"}
	if !reflect.DeepEqual(res.Report.DesugaredLists, wantLists) {
		t.Fatalf("desugared lists = %v, want %v", res.Report.DesugaredLists, wantLists)
	}
	// Verify reserved Prosa names were sanitized without colliding with existing node_rule.
	if res.Report.SanitizedNames["node"] != "node_rule_2" {
		t.Fatalf("expected node -> node_rule_2 (avoiding existing node_rule), got %#v", res.Report.SanitizedNames)
	}
	if res.Report.SanitizedNames["token"] != "token_tok" || res.Report.SanitizedNames["skip"] != "skip_tok" {
		t.Fatalf("unexpected sanitized token names: %#v", res.Report.SanitizedNames)
	}
	// Verify specific EBNF desugaring shapes.
	for _, wantSnippet := range []string{
		`node stmt_list = stmt_item ("," stmt_item)*`,
		`node word_seq = IDENT+`,
		`node empty_prefix_list = ICONST+`,
		`node sep_empty_list = ("|" IDENT)+`,
		`opt_a opt_b?`,
		`| opt_b`,
		`node node_rule_2 = token_tok skip_tok node_rule`,
	} {
		if !strings.Contains(res.Prosa, wantSnippet) {
			t.Fatalf("missing expected EBNF snippet %q in:\n%s", wantSnippet, res.Prosa)
		}
	}
	// Purely-empty rule always_empty should be omitted cleanly.
	if strings.Contains(res.Prosa, "always_empty") {
		t.Fatalf("purely empty rule should not be emitted:\n%s", res.Prosa)
	}

	// Deterministic second run must be byte-identical.
	res2, err := Convert(g, ConvertOptions{Roots: []string{"toplevel_stmt"}})
	if err != nil || res2.Prosa != res.Prosa {
		t.Fatalf("non-deterministic conversion: %v", err)
	}

	// Emitted Prosa must compile cleanly via fragments.CompileFragment!
	dir := t.TempDir()
	prosaFile := filepath.Join(dir, "converted.prosa")
	if err := os.WriteFile(prosaFile, []byte(res.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	ext := map[string]string{}
	for _, tok := range res.Report.ExternalTokens {
		ext[tok] = "token"
	}
	prog, err := fragments.CompileFragment(prosaFile, "toplevel_stmt", ext)
	if err != nil {
		t.Fatalf("fragments.CompileFragment failed: %v\nProsa:\n%s", err, res.Prosa)
	}
	if prog.Selected == nil || prog.Selected.Name != "toplevel_stmt" {
		t.Fatalf("unexpected compiled program selection: %#v", prog.Selected)
	}
}

func TestConvertNullableRootCompiles(t *testing.T) {
	src := `%%
opt_root:
    /*EMPTY*/
    | A
    ;
`
	g, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"opt_root"}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "opt.prosa")
	if err := os.WriteFile(p, []byte(res.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(p, "opt_root", map[string]string{"A": "token"}); err != nil {
		t.Fatalf("nullable root failed fragments.CompileFragment: %v\n%s", err, res.Prosa)
	}

	// Direct left-recursive rule whose recursive tail is purely empty must not emit invalid "()*".
	emptyTailSrc := `%%
list_empty_tail:
    A
    | list_empty_tail always_empty
    ;
always_empty:
    /*EMPTY*/
    ;
`
	g2, err := Parse(emptyTailSrc)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := Convert(g2, ConvertOptions{Roots: []string{"list_empty_tail"}})
	if err != nil {
		t.Fatal(err)
	}
	p2 := filepath.Join(dir, "empty_tail.prosa")
	if err := os.WriteFile(p2, []byte(res2.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(p2, "list_empty_tail", map[string]string{"A": "token"}); err != nil {
		t.Fatalf("empty-tail list failed fragments.CompileFragment: %v\n%s", err, res2.Prosa)
	}
}

func TestConvertUnloweredCyclesAndReportOnly(t *testing.T) {
	g, err := Parse(syntheticGrammar)
	if err != nil {
		t.Fatal(err)
	}

	// Precedence and SCC lowering handle a_expr and select_clause <-> simple_select automatically,
	// while unsupported zero-progress cycles (nullable_self) still fail cleanly.
	res, err := Convert(g, ConvertOptions{Roots: []string{"expr_root", "nullable_self"}})
	if err == nil {
		t.Fatalf("expected error for unlowered cycles, got Prosa:\n%s", res.Prosa)
	}
	if res.Report.Compilable {
		t.Fatalf("expected compilable=false")
	}
	if len(res.Report.NonListLeftRecursive) != 0 {
		t.Fatalf("nonListLeftRecursive = %v, want [] (a_expr lowered)", res.Report.NonListLeftRecursive)
	}
	if len(res.Report.LoweredPrecRules) != 1 || res.Report.LoweredPrecRules[0].Rule != "a_expr" {
		t.Fatalf("expected loweredPrecRules to include a_expr, got %#v", res.Report.LoweredPrecRules)
	}
	if len(res.Report.LoweredSCCs) != 1 || res.Report.LoweredSCCs[0].Kind != "stratified-binary" {
		t.Fatalf("expected loweredSCCs to include select_clause<->simple_select, got %#v", res.Report.LoweredSCCs)
	}
	wantCycles := [][]string{
		{"nullable_self", "nullable_self"},
	}
	if !reflect.DeepEqual(res.Report.IndirectLeftRecursive, wantCycles) {
		t.Fatalf("indirectLeftRecursive = %v, want %v", res.Report.IndirectLeftRecursive, wantCycles)
	}
	if len(res.Report.PrecAnnotatedRules) != 1 || res.Report.PrecAnnotatedRules[0].Rule != "a_expr" || res.Report.PrecAnnotatedRules[0].Prec != "UMINUS" {
		t.Fatalf("unexpected precAnnotatedRules: %#v", res.Report.PrecAnnotatedRules)
	}

	// ReportOnly succeeds with empty Prosa and complete diagnostic report.
	repRes, err := Convert(g, ConvertOptions{Roots: []string{"expr_root", "nullable_self"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed: %v", err)
	}
	if repRes.Prosa != "" || repRes.Report.Compilable {
		t.Fatalf("expected empty Prosa and compilable=false in ReportOnly: %#v", repRes)
	}
	if !reflect.DeepEqual(repRes.Report, res.Report) {
		t.Fatalf("ReportOnly report differs from error report")
	}
}

func TestBisonCharEscapesAndEmptyRoot(t *testing.T) {
	// Hexadecimal (\x41) and octal (\101) escapes both decode to single terminal 'A'.
	src := `%%
S:
    'x' '\x41'
    | 'y' '\101'
    ;
`
	g, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse escapes failed: %v", err)
	}
	alts := g.ByName["S"].Alternatives
	if len(alts) != 2 || alts[0].Symbols[1].Name != "A" || alts[1].Symbols[1].Name != "A" {
		t.Fatalf("expected both \\x41 and \\101 to decode to 'A', got %#v", alts)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"S"}})
	if err != nil {
		t.Fatalf("Convert escapes failed: %v", err)
	}
	if !strings.Contains(res.Prosa, `"x" "A"`) || !strings.Contains(res.Prosa, `"y" "A"`) {
		t.Fatalf("expected decoded \"A\" terminals in Prosa:\n%s", res.Prosa)
	}

	// Empty-only root S: %empty; must report compilable=false and emptyRoots=["S"]
	// in both normal mode (with error) and report-only mode (without error).
	emptySrc := `%%
S:
    %empty
    ;
`
	gEmpty, err := Parse(emptySrc)
	if err != nil {
		t.Fatal(err)
	}
	resErr, err := Convert(gEmpty, ConvertOptions{Roots: []string{"S"}})
	if err == nil || !strings.Contains(err.Error(), "empty-only roots") {
		t.Fatalf("expected empty-only root error, got %v", err)
	}
	if resErr.Report.Compilable || !reflect.DeepEqual(resErr.Report.EmptyRoots, []string{"S"}) {
		t.Fatalf("expected compilable=false and emptyRoots=[S], got %#v", resErr.Report)
	}
	resRep, err := Convert(gEmpty, ConvertOptions{Roots: []string{"S"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed on empty-only root: %v", err)
	}
	if resRep.Prosa != "" || resRep.Report.Compilable || !reflect.DeepEqual(resRep.Report.EmptyRoots, []string{"S"}) {
		t.Fatalf("unexpected ReportOnly result on empty-only root: %#v", resRep)
	}
}

func TestPrefixFactoringRecognitionRuntime(t *testing.T) {
	// Synthetic TransactionStmt-shaped grammar with short alternatives before
	// extended TO / PREPARED forms, exercising ordered-choice prefix factoring.
	src := `%token COMMIT ROLLBACK WORK TRANSACTION AND NO CHAIN TO SAVEPOINT PREPARED RELEASE IDENT SCONST
%%
tx:
    COMMIT opt_tx opt_chain
    | ROLLBACK opt_tx opt_chain
    | RELEASE SAVEPOINT col_id
    | RELEASE col_id
    | ROLLBACK opt_tx TO SAVEPOINT col_id
    | ROLLBACK opt_tx TO col_id
    | COMMIT PREPARED SCONST
    | ROLLBACK PREPARED SCONST
    ;
opt_tx:
    /*EMPTY*/
    | WORK
    | TRANSACTION
    ;
opt_chain:
    /*EMPTY*/
    | AND CHAIN
    | AND NO CHAIN
    ;
col_id:
    IDENT
    | SAVEPOINT
    ;
`
	g, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"tx"}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "tx.prosa")
	if err := os.WriteFile(prosaPath, []byte(res.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, prosaPath, "tx", res.Report.ExternalTokens, [][]string{
		{"ROLLBACK"},
		{"ROLLBACK", "WORK"},
		{"ROLLBACK", "WORK", "AND", "CHAIN"},
		{"ROLLBACK", "TO", "IDENT"},
		{"ROLLBACK", "TO", "SAVEPOINT", "IDENT"},
		{"ROLLBACK", "WORK", "TO", "SAVEPOINT", "IDENT"},
		{"ROLLBACK", "PREPARED", "SCONST"},
		{"COMMIT"},
		{"COMMIT", "PREPARED", "SCONST"},
		{"RELEASE", "IDENT"},
		{"RELEASE", "SAVEPOINT"},
		{"RELEASE", "SAVEPOINT", "IDENT"},
	}, [][]string{
		{"ROLLBACK", "PREPARED"},
		{"COMMIT", "TO", "IDENT"},
	})
}

func verifyGeneratedTokenRecognition(t *testing.T, prosaPath, root string, extTokens []string, accept, reject [][]string) {
	t.Helper()
	testutil.VerifyGeneratedTokenRecognition(t, prosaPath, root, testTokenBindingsJSON(t, extTokens), accept, reject)
}

func TestGreedyOverlapRefusedAndDisjointBoundariesRecognized(t *testing.T) {
	// 1. Optional boundary overlap: start: opt A; opt: %empty | A;
	// Lowering to `opt? A` would greedily consume A on input [A], so conversion
	// must diagnose the FIRST∩FOLLOW overlap and refuse emission.
	optOverlapSrc := `%token A
%%
start: opt A ;
opt: %empty | A ;
`
	gOpt, err := Parse(optOverlapSrc)
	if err != nil {
		t.Fatal(err)
	}
	optRes, err := Convert(gOpt, ConvertOptions{Roots: []string{"start"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap error for opt+A, got err=%v prosa=%q", err, optRes.Prosa)
	}
	if optRes.Report.Compilable {
		t.Fatalf("expected compilable=false for opt+A")
	}
	wantOpt := []GreedyOverlapRef{{Rule: "opt", Kind: "optional", Tokens: []string{"A"}}}
	if !reflect.DeepEqual(optRes.Report.GreedyOverlaps, wantOpt) {
		t.Fatalf("opt GreedyOverlaps = %#v, want %#v", optRes.Report.GreedyOverlaps, wantOpt)
	}
	optRep, err := Convert(gOpt, ConvertOptions{Roots: []string{"start"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed on opt+A: %v", err)
	}
	if optRep.Prosa != "" || optRep.Report.Compilable || !reflect.DeepEqual(optRep.Report.GreedyOverlaps, wantOpt) {
		t.Fatalf("unexpected ReportOnly result on opt+A: %#v", optRep)
	}

	// 2. List repetition boundary overlap: start: list A; list: A | list A;
	// Lowering to `list A` with `list = A+` would greedily consume the trailing A
	// on input [A, A], so conversion must diagnose the overlap and refuse emission.
	listOverlapSrc := `%token A
%%
start: list A ;
list: A | list A ;
`
	gList, err := Parse(listOverlapSrc)
	if err != nil {
		t.Fatal(err)
	}
	listRes, err := Convert(gList, ConvertOptions{Roots: []string{"start"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap error for list+A, got err=%v prosa=%q", err, listRes.Prosa)
	}
	if listRes.Report.Compilable {
		t.Fatalf("expected compilable=false for list+A")
	}
	wantList := []GreedyOverlapRef{{Rule: "list", Kind: "list", Tokens: []string{"A"}}}
	if !reflect.DeepEqual(listRes.Report.GreedyOverlaps, wantList) {
		t.Fatalf("list GreedyOverlaps = %#v, want %#v", listRes.Report.GreedyOverlaps, wantList)
	}
	listRep, err := Convert(gList, ConvertOptions{Roots: []string{"start"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed on list+A: %v", err)
	}
	if listRep.Prosa != "" || listRep.Report.Compilable || !reflect.DeepEqual(listRep.Report.GreedyOverlaps, wantList) {
		t.Fatalf("unexpected ReportOnly result on list+A: %#v", listRep)
	}

	// 3. Disjoint boundaries (opt before B, list of A before B) must remain
	// compilable and recognize exact token streams in a generated LeafKit parser.
	disjointSrc := `%token A B
%%
start:
    opt B
    | list B
    ;
opt:
    %empty
    | A
    ;
list:
    A
    | list A
    ;
`
	gDisj, err := Parse(disjointSrc)
	if err != nil {
		t.Fatal(err)
	}
	disjRes, err := Convert(gDisj, ConvertOptions{Roots: []string{"start"}})
	if err != nil {
		t.Fatalf("disjoint boundary Convert failed: %v", err)
	}
	if !disjRes.Report.Compilable || len(disjRes.Report.GreedyOverlaps) != 0 {
		t.Fatalf("unexpected disjoint report: %#v", disjRes.Report)
	}
	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "disjoint.prosa")
	if err := os.WriteFile(prosaPath, []byte(disjRes.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, prosaPath, "start", disjRes.Report.ExternalTokens, [][]string{
		{"B"},
		{"A", "B"},
		{"A", "A", "B"},
		{"A", "A", "A", "B"},
	}, [][]string{
		{"A"},
		{"A", "A"},
	})
}

func TestMixedSelfEdgeAndIndirectCycleWitness(t *testing.T) {
	// SCC {a, b} contains both a nullable-prefix self-edge a -> a and the
	// indirect cycle a -> b -> a. Both witnesses must be reported deterministically.
	src := `%%
a:
    opt a 'x'
    | b 'x'
    | 'a'
    ;
b:
    a 'y'
    | 'b'
    ;
opt:
    %empty
    | 'o'
    ;
`
	g, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"a"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed: %v", err)
	}
	if res.Report.Compilable {
		t.Fatalf("expected compilable=false")
	}
	wantCycles := [][]string{
		{"a", "a"},
		{"a", "b", "a"},
	}
	if !reflect.DeepEqual(res.Report.IndirectLeftRecursive, wantCycles) {
		t.Fatalf("indirectLeftRecursive = %v, want %v", res.Report.IndirectLeftRecursive, wantCycles)
	}
}

func TestIndirectPrefixChoiceAndListBaseRecognition(t *testing.T) {
	// 1. Distinct nonterminals sharing a terminal prefix:
	//    entry: short | long; short: A; long: A B;
	//    Exact terminal-length ordering emits `long | short`, so both [A] and [A, B] match.
	choiceSrc := `%token A B
%%
entry:
    short
    | long
    ;
short:
    A
    ;
long:
    A B
    ;
`
	g1, err := Parse(choiceSrc)
	if err != nil {
		t.Fatal(err)
	}
	res1, err := Convert(g1, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert(short|long) failed: %v", err)
	}
	dir := t.TempDir()
	p1 := filepath.Join(dir, "choice.prosa")
	if err := os.WriteFile(p1, []byte(res1.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, p1, "entry", res1.Report.ExternalTokens, [][]string{
		{"A"},
		{"A", "B"},
	}, [][]string{
		{"B"},
		{"A", "B", "B"},
	})

	// 2. List base alternatives sharing a terminal prefix through a nonterminal:
	//    entry: A | long | entry C; long: A B;
	//    Exact terminal-length ordering emits `(long | A) C*`, recognizing [A, C] and [A, B, C].
	listSrc := `%token A B C
%%
entry:
    A
    | long
    | entry C
    ;
long:
    A B
    ;
`
	g2, err := Parse(listSrc)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := Convert(g2, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert(list base) failed: %v", err)
	}
	p2 := filepath.Join(dir, "list_base.prosa")
	if err := os.WriteFile(p2, []byte(res2.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, p2, "entry", res2.Report.ExternalTokens, [][]string{
		{"A"},
		{"A", "C"},
		{"A", "B"},
		{"A", "B", "C"},
		{"A", "B", "C", "C"},
	}, [][]string{
		{"C"},
		{"A", "B", "A"},
	})

	// 3. Overlapping multi-length rules (r1: A | A B C; r2: A B;) also preserve
	//    full recognition across [A], [A, B], and [A, B, C] under -choice-policy longest.
	overlapChoiceSrc := `%token A B C
%%
entry:
    r1
    | r2
    ;
r1:
    A
    | A B C
    ;
r2:
    A B
    ;
`
	g3, err := Parse(overlapChoiceSrc)
	if err != nil {
		t.Fatal(err)
	}
	res3, err := Convert(g3, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert(r1|r2) failed: %v", err)
	}
	p3 := filepath.Join(dir, "overlap_choice.prosa")
	if err := os.WriteFile(p3, []byte(res3.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, p3, "entry", res3.Report.ExternalTokens, [][]string{
		{"A"},
		{"A", "B"},
		{"A", "B", "C"},
	}, [][]string{
		{"B"},
		{"A", "C"},
	})

	// 4. Nested longest choice whose longer alternative can consume a required
	//    caller token (entry: choice B C; choice: short | long; short: A; long: A B;)
	//    must be diagnosed in greedyOverlaps and refused cleanly before emission.
	nestedSrc := `%token A B C
%%
entry:
    choice B C
    ;
choice:
    short
    | long
    ;
short:
    A
    ;
long:
    A B
    ;
`
	g4, err := Parse(nestedSrc)
	if err != nil {
		t.Fatal(err)
	}
	res4, err := Convert(g4, ConvertOptions{Roots: []string{"entry"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap refusal for nested choice+B, got err=%v prosa=%q", err, res4.Prosa)
	}
	wantNested := []GreedyOverlapRef{{Rule: "choice", Kind: "choice", Tokens: []string{"B"}}}
	if res4.Report.Compilable || !reflect.DeepEqual(res4.Report.GreedyOverlaps, wantNested) {
		t.Fatalf("unexpected nested overlap report: %#v", res4.Report)
	}
	rep4, err := Convert(g4, ConvertOptions{Roots: []string{"entry"}, ReportOnly: true})
	if err != nil {
		t.Fatalf("ReportOnly failed on nested choice overlap: %v", err)
	}
	if rep4.Prosa != "" || rep4.Report.Compilable || !reflect.DeepEqual(rep4.Report.GreedyOverlaps, wantNested) {
		t.Fatalf("unexpected ReportOnly result on nested choice overlap: %#v", rep4)
	}

	// 5. Factored list tail consuming a required caller token:
	//    entry: list C D; list: A | list B | list B C;
	tailOverlapSrc := `%token A B C D
%%
entry:
    list C D
    ;
list:
    A
    | list B
    | list B C
    ;
`
	g5, err := Parse(tailOverlapSrc)
	if err != nil {
		t.Fatal(err)
	}
	res5, err := Convert(g5, ConvertOptions{Roots: []string{"entry"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap refusal for list tail+C, got err=%v prosa=%q", err, res5.Prosa)
	}
	wantTail := []GreedyOverlapRef{{Rule: "list", Kind: "choice", Tokens: []string{"C"}}}
	if res5.Report.Compilable || !reflect.DeepEqual(res5.Report.GreedyOverlaps, wantTail) {
		t.Fatalf("unexpected list tail overlap report: %#v", res5.Report)
	}
	rep5, err := Convert(g5, ConvertOptions{Roots: []string{"entry"}, ReportOnly: true})
	if err != nil || rep5.Prosa != "" || rep5.Report.Compilable || !reflect.DeepEqual(rep5.Report.GreedyOverlaps, wantTail) {
		t.Fatalf("unexpected ReportOnly result on list tail overlap: %v %#v", err, rep5)
	}

	// 6. Nullable prefix hiding a longest-choice continuation:
	//    entry: choice B C; choice: A | opt B; opt: %empty | A;
	nullPrefSrc := `%token A B C
%%
entry:
    choice B C
    ;
choice:
    A
    | opt B
    ;
opt:
    %empty
    | A
    ;
`
	g6, err := Parse(nullPrefSrc)
	if err != nil {
		t.Fatal(err)
	}
	res6, err := Convert(g6, ConvertOptions{Roots: []string{"entry"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap refusal for nullable prefix choice+B, got err=%v prosa=%q", err, res6.Prosa)
	}
	wantNullPref := []GreedyOverlapRef{{Rule: "choice", Kind: "choice", Tokens: []string{"B"}}}
	if res6.Report.Compilable || !reflect.DeepEqual(res6.Report.GreedyOverlaps, wantNullPref) {
		t.Fatalf("unexpected nullable prefix overlap report: %#v", res6.Report)
	}
	rep6, err := Convert(g6, ConvertOptions{Roots: []string{"entry"}, ReportOnly: true})
	if err != nil || rep6.Prosa != "" || rep6.Report.Compilable || !reflect.DeepEqual(rep6.Report.GreedyOverlaps, wantNullPref) {
		t.Fatalf("unexpected ReportOnly result on nullable prefix overlap: %v %#v", err, rep6)
	}

	// 7. Distinguishable list tails sharing only a leading token (B D vs B C D)
	// before caller token C must NOT be falsely rejected as a choice overlap:
	// the shorter tail requires D immediately after B and cannot match a prefix
	// of B C D, so the generated longest-choice parser accepts both tails,
	// combinations thereof, and rejects inputs missing the required final C.
	distListSrc := `%token A B C D
%%
entry:
    list C
    ;
list:
    A
    | list B D
    | list B C D
    ;
`
	g7, err := Parse(distListSrc)
	if err != nil {
		t.Fatal(err)
	}
	res7, err := Convert(g7, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert distinguishable list tails failed: %v", err)
	}
	if !res7.Report.Compilable || len(res7.Report.GreedyOverlaps) != 0 {
		t.Fatalf("expected compilable=true with zero overlaps, got %#v", res7.Report)
	}
	distDir := t.TempDir()
	distPath := filepath.Join(distDir, "dist_list.prosa")
	if err := os.WriteFile(distPath, []byte(res7.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	verifyGeneratedTokenRecognition(t, distPath, "entry", res7.Report.ExternalTokens, [][]string{
		{"A", "C"},
		{"A", "B", "D", "C"},
		{"A", "B", "C", "D", "C"},
		{"A", "B", "D", "B", "C", "D", "C"},
		{"A", "B", "C", "D", "B", "D", "C"},
	}, [][]string{
		{"A"},
		{"A", "B", "D"},
		{"A", "B", "C", "D"},
		{"A", "B", "C"},
	})

	// 8. Nullable residual tail after shared unit prefix (B opt_d vs B C) before
	// caller token C CAN finish immediately after B when opt_d is empty, letting
	// B C steal the caller's C on [A, B, C]. Must be diagnosed and refused.
	nullTailSrc := `%token A B C D
%%
entry:
    list C
    ;
list:
    A
    | list B opt_d
    | list B C
    ;
opt_d:
    %empty
    | D
    ;
`
	g8, err := Parse(nullTailSrc)
	if err != nil {
		t.Fatal(err)
	}
	res8, err := Convert(g8, ConvertOptions{Roots: []string{"entry"}})
	if err == nil || !strings.Contains(err.Error(), "greedy overlaps") {
		t.Fatalf("expected greedy overlap refusal for nullable residual list tail, got err=%v prosa=%q", err, res8.Prosa)
	}
	wantNullTail := []GreedyOverlapRef{{Rule: "list", Kind: "choice", Tokens: []string{"C"}}}
	if res8.Report.Compilable || !reflect.DeepEqual(res8.Report.GreedyOverlaps, wantNullTail) {
		t.Fatalf("unexpected nullable residual list tail report: %#v", res8.Report)
	}
	rep8, err := Convert(g8, ConvertOptions{Roots: []string{"entry"}, ReportOnly: true})
	if err != nil || rep8.Prosa != "" || rep8.Report.Compilable || !reflect.DeepEqual(rep8.Report.GreedyOverlaps, wantNullTail) {
		t.Fatalf("unexpected ReportOnly result on nullable residual list tail: %v %#v", err, rep8)
	}
}

func TestQuotedTokenAliasPreservesTokenKind(t *testing.T) {
	// %token IDENT "identifier" resolves "identifier" to external token IDENT
	// in productions, precedence tiers, and %prec annotations.
	precSrc := `%token IDENT "identifier"
%left "identifier"
%%
entry:
    "identifier" %prec "identifier"
    ;
`
	gPrec, err := Parse(precSrc)
	if err != nil {
		t.Fatalf("Parse quoted alias failed: %v", err)
	}
	if len(gPrec.Precedence) != 1 || len(gPrec.Precedence[0].Symbols) != 1 ||
		gPrec.Precedence[0].Symbols[0].IsLiteral || gPrec.Precedence[0].Symbols[0].Name != "IDENT" {
		t.Fatalf("expected precedence alias to resolve to IDENT, got %#v", gPrec.Precedence)
	}
	if gPrec.ByName["entry"].Alternatives[0].Prec != "IDENT" {
		t.Fatalf("expected %%prec alias to resolve to IDENT, got %#v", gPrec.ByName["entry"].Alternatives[0])
	}

	// Forward-referenced precedence alias: %left "addition" declared before
	// %token ADD "addition" must produce the exact same precedence tier, %prec
	// target, and emitted Prosa as declaring %token first, while preserving tier order.
	fwdBeforeSrc := `%left "addition"
%right MUL
%token ADD "addition"
%token MUL
%%
entry:
    ADD %prec "addition"
    ;
`
	fwdAfterSrc := `%token ADD "addition"
%token MUL
%left "addition"
%right MUL
%%
entry:
    ADD %prec "addition"
    ;
`
	gFwdBefore, err := Parse(fwdBeforeSrc)
	if err != nil {
		t.Fatalf("Parse forward precedence alias failed: %v", err)
	}
	gFwdAfter, err := Parse(fwdAfterSrc)
	if err != nil {
		t.Fatalf("Parse normal precedence alias failed: %v", err)
	}
	for label, gCur := range map[string]*Grammar{"before": gFwdBefore, "after": gFwdAfter} {
		if len(gCur.Precedence) != 2 ||
			gCur.Precedence[0].Level != 1 || gCur.Precedence[0].Assoc != PrecLeft ||
			!reflect.DeepEqual(gCur.Precedence[0].Symbols, []Symbol{{Name: "ADD"}}) ||
			gCur.Precedence[1].Level != 2 || gCur.Precedence[1].Assoc != PrecRight ||
			!reflect.DeepEqual(gCur.Precedence[1].Symbols, []Symbol{{Name: "MUL"}}) {
			t.Fatalf("%s: unexpected precedence tiers %#v", label, gCur.Precedence)
		}
		if gCur.ByName["entry"].Alternatives[0].Prec != "ADD" {
			t.Fatalf("%s: expected %%prec ADD, got %#v", label, gCur.ByName["entry"].Alternatives[0])
		}
	}
	resFwdBefore, err := Convert(gFwdBefore, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert forward precedence alias failed: %v", err)
	}
	resFwdAfter, err := Convert(gFwdAfter, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert normal precedence alias failed: %v", err)
	}
	if !strings.Contains(resFwdBefore.Prosa, "node entry = ADD") || resFwdBefore.Prosa != resFwdAfter.Prosa {
		t.Fatalf("forward alias Prosa mismatch:\nbefore:\n%s\nafter:\n%s", resFwdBefore.Prosa, resFwdAfter.Prosa)
	}

	// Typed character-literal %token declarations preserve type tags and line
	// numbers in Grammar.Tokens while RHS literals still lower as inline literals.
	typedCharSrc := `%union { int value; }
%token <value> '+' '-'
%type <value> entry
%%
entry: '+' | '-';
`
	gChar, err := Parse(typedCharSrc)
	if err != nil {
		t.Fatalf("Parse typed char %%token failed: %v", err)
	}
	wantCharTokens := []TokenDecl{
		{Name: "+", Type: "value", IsLiteral: true, Line: 2},
		{Name: "-", Type: "value", IsLiteral: true, Line: 2},
	}
	if !reflect.DeepEqual(gChar.Tokens, wantCharTokens) {
		t.Fatalf("typed char Tokens = %#v, want %#v", gChar.Tokens, wantCharTokens)
	}
	resChar, err := Convert(gChar, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert typed char %%token failed: %v", err)
	}
	if len(resChar.Report.ExternalTokens) != 0 || !reflect.DeepEqual(resChar.Report.InlineLiterals, []string{"+", "-"}) {
		t.Fatalf("unexpected typed char report: %#v", resChar.Report)
	}
	if !strings.Contains(resChar.Prosa, "\"+\"") || !strings.Contains(resChar.Prosa, "| \"-\"") {
		t.Fatalf("expected inline literal lowering in Prosa:\n%s", resChar.Prosa)
	}

	// Typed character-literal token with quoted alias (%token <value> '+' "plus")
	// preserves alias, semantic type, literal identity in precedence/%prec/RHS,
	// and emits the inline "+" literal.
	charAliasSrc := `%union { int value; }
%token <value> '+' "plus"
%left "plus"
%%
entry: "plus" %prec "plus";
`
	gCharAlias, err := Parse(charAliasSrc)
	if err != nil {
		t.Fatalf("Parse typed char alias failed: %v", err)
	}
	wantCharAliasTokens := []TokenDecl{{Name: "+", Type: "value", Alias: "plus", IsLiteral: true, Line: 2}}
	if !reflect.DeepEqual(gCharAlias.Tokens, wantCharAliasTokens) {
		t.Fatalf("char alias Tokens = %#v, want %#v", gCharAlias.Tokens, wantCharAliasTokens)
	}
	if len(gCharAlias.Precedence) != 1 || gCharAlias.Precedence[0].Assoc != PrecLeft ||
		!reflect.DeepEqual(gCharAlias.Precedence[0].Symbols, []Symbol{{Name: "+", IsLiteral: true}}) {
		t.Fatalf("char alias Precedence = %#v", gCharAlias.Precedence)
	}
	if gCharAlias.ByName["entry"].Alternatives[0].Prec != "'+'" {
		t.Fatalf("char alias %%prec = %q, want \"'+'\"", gCharAlias.ByName["entry"].Alternatives[0].Prec)
	}
	resCharAlias, err := Convert(gCharAlias, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert typed char alias failed: %v", err)
	}
	if len(resCharAlias.Report.ExternalTokens) != 0 || !reflect.DeepEqual(resCharAlias.Report.InlineLiterals, []string{"+"}) {
		t.Fatalf("unexpected char alias report: %#v", resCharAlias.Report)
	}
	if !strings.Contains(resCharAlias.Prosa, `node entry = "+"`) {
		t.Fatalf("expected inline \"+\" in Prosa:\n%s", resCharAlias.Prosa)
	}

	// Dotted Bison symbols (both %token VAL.NUM "number" and reachable dotted
	// start/list nonterminal calc.entry) stay intact through lexing, alias
	// resolution, and closure extraction before Prosa identifier sanitization.
	dottedSrc := `%token VAL.NUM "number"
%start calc.entry
%%
calc.entry:
    "number"
    | calc.entry ',' "number"
    ;
`
	gDot, err := Parse(dottedSrc)
	if err != nil {
		t.Fatalf("Parse dotted symbols failed: %v", err)
	}
	if gDot.Start != "calc.entry" {
		t.Fatalf("dotted Start = %q, want calc.entry", gDot.Start)
	}
	if len(gDot.Tokens) != 1 || gDot.Tokens[0].Name != "VAL.NUM" || gDot.Tokens[0].Alias != "number" {
		t.Fatalf("dotted Tokens = %#v", gDot.Tokens)
	}
	resDot, err := Convert(gDot, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert dotted symbols failed: %v", err)
	}
	if !resDot.Report.Compilable {
		t.Fatalf("expected dotted symbols compilable=true, got %#v", resDot.Report)
	}
	if !reflect.DeepEqual(resDot.Report.ExternalTokens, []string{"VAL_NUM_tok"}) {
		t.Fatalf("dotted ExternalTokens = %#v, want [VAL_NUM_tok]", resDot.Report.ExternalTokens)
	}
	if resDot.Report.SanitizedNames["VAL.NUM"] != "VAL_NUM_tok" || resDot.Report.SanitizedNames["calc.entry"] != "calc_entry_rule" {
		t.Fatalf("dotted SanitizedNames = %#v", resDot.Report.SanitizedNames)
	}
	dotDir := t.TempDir()
	dotPath := filepath.Join(dotDir, "dotted.prosa")
	if err := os.WriteFile(dotPath, []byte(resDot.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(dotPath, "calc_entry_rule", map[string]string{"VAL_NUM_tok": "token"}); err != nil {
		t.Fatalf("CompileFragment(calc_entry_rule) failed: %v\n%s", err, resDot.Prosa)
	}

	// Reserved Prosa keyword "expr" must be
	// sanitized for both nonterminal roots and external tokens so CompileFragment succeeds.
	reservedExprSrc := `%token VAL
%start expr
%%
expr: VAL;
`
	gExpr, err := Parse(reservedExprSrc)
	if err != nil {
		t.Fatalf("Parse reserved expr failed: %v", err)
	}
	resExpr, err := Convert(gExpr, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert reserved expr failed: %v", err)
	}
	if !resExpr.Report.Compilable || resExpr.Report.SanitizedNames["expr"] != "expr_rule" {
		t.Fatalf("unexpected reserved expr report: %#v", resExpr.Report)
	}
	exprPath := filepath.Join(dotDir, "reserved_expr.prosa")
	if err := os.WriteFile(exprPath, []byte(resExpr.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(exprPath, resExpr.Report.SanitizedNames["expr"], map[string]string{"VAL": "token"}); err != nil {
		t.Fatalf("CompileFragment(expr_rule) failed: %v\n%s", err, resExpr.Prosa)
	}

	// Undeclared string alias fails with a source diagnostic, and standalone
	// quoted terminals in %left/%right/%nonassoc are rejected instead of
	// silently collapsing onto the preceding token.
	if _, err := Parse("%%\nentry: \"missing\" ;\n"); err == nil || !strings.Contains(err.Error(), "undeclared string token alias") {
		t.Fatalf("expected undeclared string token alias error, got %v", err)
	}
	if _, err := Parse("%token ADD\n%left ADD \"minus\"\n%%\nentry: ADD | \"minus\" ;\n"); err == nil || !strings.Contains(err.Error(), "unsupported standalone quoted terminal") {
		t.Fatalf("expected standalone quoted terminal error in %%left, got %v", err)
	}

	// Typed midrule action (<marker>{ ... }) is skipped cleanly while retaining exact symbols.
	midruleSrc := `%union { int marker; }
%token A B
%%
entry: A <marker>{ $$ = 1; } B { (void)$2; } ;
`
	gMid, err := Parse(midruleSrc)
	if err != nil {
		t.Fatalf("Parse typed midrule action failed: %v", err)
	}
	if len(gMid.Productions) != 1 || len(gMid.Productions[0].Alternatives) != 1 {
		t.Fatalf("unexpected typed midrule production: %#v", gMid.Productions)
	}
	wantMidSyms := []Symbol{{Name: "A"}, {Name: "B"}}
	if !reflect.DeepEqual(gMid.Productions[0].Alternatives[0].Symbols, wantMidSyms) {
		t.Fatalf("typed midrule symbols = %#v, want %#v", gMid.Productions[0].Alternatives[0].Symbols, wantMidSyms)
	}

	// End-to-end generated LeafKit parser accepts IDENT with arbitrary text and
	// rejects a different token kind carrying the alias text "identifier".
	src := `%token IDENT "identifier"
%%
entry:
    "identifier"
    ;
`
	g, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"entry"}})
	if err != nil {
		t.Fatalf("Convert quoted alias failed: %v", err)
	}
	if !reflect.DeepEqual(res.Report.ExternalTokens, []string{"IDENT"}) || len(res.Report.InlineLiterals) != 0 {
		t.Fatalf("expected externalTokens=[IDENT] and empty inlineLiterals, got %#v", res.Report)
	}
	if !strings.Contains(res.Prosa, "node entry = IDENT") {
		t.Fatalf("expected node entry = IDENT in Prosa:\n%s", res.Prosa)
	}

	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "alias.prosa")
	if err := os.WriteFile(prosaPath, []byte(res.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	b := &gogen.Bindings{
		Operands: map[string]gogen.Operand{
			"IDENT": {Kind: "token", Rule: `p.Tok(p.Kind("IDENT"))`},
		},
		Rules: map[string]gogen.RuleBinding{
			"entry": {},
		},
	}
	prog, err := fragments.CompileFragment(prosaPath, "entry", b.External())
	if err != nil {
		t.Fatal(err)
	}
	code, err := gogen.Generate(prog, gogen.Options{Package: "aliasrecog", Bindings: b, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatal(err)
	}
	modDir := t.TempDir()
	mod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte(strings.Replace(string(mod), "module github.com/xiam/prosa", "module fixture", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile("../go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.sum"), sum, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "rules.go"), code, 0600); err != nil {
		t.Fatal(err)
	}
	testSrc := `package aliasrecog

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

func runOne(t *testing.T, tok p.Token) error {
	t.Helper()
	builders := p.Builders[*node]{
		Node:  func(b p.Build[*node]) (*node, error) { return &node{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File:  func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse: %v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": Prosaentry()}}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = engine.Start(&tokSrc{[]p.Token{tok}}, "").Run()
	return err
}

func TestAliasTokenKind(t *testing.T) {
	// Token with declared kind IDENT and arbitrary spelling must be accepted.
	if err := runOne(t, p.Token{Kind: "IDENT", Text: "arbitrary_name", Span: tree.Span{Source: "test", Start: 0, End: 1}}); err != nil {
		t.Fatalf("rejected IDENT with different text: %v", err)
	}
	// Token with alias text "identifier" but wrong kind must be rejected.
	if err := runOne(t, p.Token{Kind: "OTHER", Text: "identifier", Span: tree.Span{Source: "test", Start: 0, End: 1}}); err == nil {
		t.Fatal("accepted non-IDENT token carrying only alias text")
	}
}
`
	if err := os.WriteFile(filepath.Join(modDir, "alias_test.go"), []byte(testSrc), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-mod=readonly", "-count=1", "./...")
	cmd.Dir = modDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated alias recognition test failed: %v\n%s", err, out)
	}
}

func TestHighByteBisonLiteralsRejected(t *testing.T) {
	// Distinct high-byte Bison escapes (\200 = 0x80, \377 = 0xFF, \x80) cannot
	// be represented as distinct Prosa UTF-8 string literals and must fail with
	// a source diagnostic rather than collapsing to U+FFFD.
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{"octal-200", "%%\nS: '\\200' ;\n", "non-ASCII byte literal 0x80"},
		{"octal-377", "%%\nS: '\\377' ;\n", "non-ASCII byte literal 0xff"},
		{"hex-80", "%%\nS: '\\x80' ;\n", "non-ASCII byte literal 0x80"},
		{"both-200-377", "%%\nS: '\\200' | '\\377' ;\n", "non-ASCII byte literal 0x80"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.src); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}
