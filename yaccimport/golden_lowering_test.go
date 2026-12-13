package yaccimport

import "testing"

// TestLoweringGoldenOutputHashes locks byte-identical emitted Prosa across all
// core lowering strategies (pure list, list guard, simple p.Expr, restricted
// b_expr, full shift-prec a_expr, stratified binary SCC, mixed JOIN SCC, and
// non-operator %prec continuation exclusion) in default CI.
func TestLoweringGoldenOutputHashes(t *testing.T) {
	cases := []struct {
		name         string
		yacc         string
		root         string
		choicePolicy string
		wantSHA256   string
	}{
		{
			name: "pure-list-and-nullable",
			yacc: `%token A B
%%
top: items opt_tail ;
items: A | items ',' A ;
opt_tail: B | %empty ;
%%
`,
			root:         "top",
			choicePolicy: "longest",
			wantSHA256:   "146efbaf7a0a87db3b0b3041669f5de6d4474a172ca160acf27679822e6293ff",
		},
		{
			name: "list-guard-prec-and-safe-list",
			yacc: `%token IDENT NUM AND_SYM EQ_SYM
%left AND_SYM
%nonassoc EQ_SYM
%%
expr: bool_pri | expr AND_SYM bool_pri ;
bool_pri:
    primary
    | bool_pri EQ_SYM primary %prec EQ_SYM
    ;
primary: IDENT | NUM ;
%%
`,
			root:         "expr",
			choicePolicy: "longest",
			wantSHA256:   "aa9eb7c5d4541cdeb1d17ec591eba592994565a46f27f26a9114eedf566c8eed",
		},
		{
			name: "simple-p-expr",
			yacc: `%token NUM
%left '+' '-'
%left '*' '/'
%right UMINUS
%%
expr:
    NUM
    | expr '+' expr
    | expr '-' expr
    | expr '*' expr
    | expr '/' expr
    | '-' expr %prec UMINUS
    | '(' expr ')'
    ;
%%
`,
			root:         "expr",
			choicePolicy: "longest",
			wantSHA256:   "2c0390a47035c993853281a75a7eab5f6002c2705d849e6f4085697095dd1c38",
		},
		{
			name: "restricted-b-expr",
			yacc: `%token IDENT NUM OP IS DISTINCT FROM DOCUMENT
%nonassoc IS
%left OP
%left '+' '-'
%left '*' '/'
%right UMINUS
%%
b_expr:
    c_expr
    | '+' b_expr %prec UMINUS
    | '-' b_expr %prec UMINUS
    | b_expr '+' b_expr
    | b_expr '-' b_expr
    | b_expr '*' b_expr
    | b_expr '/' b_expr
    | b_expr OP b_expr
    | b_expr IS DISTINCT FROM b_expr %prec IS
    | b_expr IS DOCUMENT %prec IS
    ;
c_expr: IDENT | NUM | '(' b_expr ')' ;
%%
`,
			root:         "b_expr",
			choicePolicy: "longest",
			wantSHA256:   "c3f272fcfc08a6e283d17dc290d7668d64271ba9fcac429292f87e3a66493b9f",
		},
		{
			name: "split-prec-postfix",
			yacc: `%token ID COLLATE_SYM OR_OR_SYM
%left OR_OR_SYM
%left '+'
%right NEG
%left COLLATE_SYM
%%
simple_expr:
    ID
    | simple_expr OR_OR_SYM simple_expr
    | simple_expr '+' simple_expr
    | '-' simple_expr %prec NEG
    | simple_expr COLLATE_SYM ID %prec NEG
    | '(' simple_expr ')'
    ;
%%
`,
			root:         "simple_expr",
			choicePolicy: "longest",
			wantSHA256:   "2763fd1769ac79b6e34ac4a06c32f94ab02226904f3388fb0f2d7b72aec736df",
		},
		{
			name: "full-shift-prec-a-expr",
			yacc: `%token IDENT NUM OR AND NOT NOT_LA IS NULL_P IN_P LIKE TYPECAST AT TIME ZONE COLLATE
%left OR
%left AND
%right NOT
%nonassoc IS
%nonassoc '<' '>' '='
%nonassoc IN_P LIKE NOT_LA
%left '+' '-'
%left '*' '/'
%left AT
%left COLLATE
%right UMINUS
%left TYPECAST
%%
a_expr:
    c_expr
    | a_expr TYPECAST IDENT
    | a_expr COLLATE IDENT
    | a_expr AT TIME ZONE a_expr %prec AT
    | '+' a_expr %prec UMINUS
    | '-' a_expr %prec UMINUS
    | a_expr '+' a_expr
    | a_expr '-' a_expr
    | a_expr '*' a_expr
    | a_expr '/' a_expr
    | a_expr '<' a_expr
    | a_expr LIKE a_expr
    | a_expr NOT_LA LIKE a_expr %prec LIKE
    | a_expr IS NULL_P %prec IS
    | a_expr AND a_expr
    | a_expr OR a_expr
    | NOT a_expr
    ;
c_expr: IDENT | NUM | '(' a_expr ')' ;
%%
`,
			root:         "a_expr",
			choicePolicy: "longest",
			wantSHA256:   "082c29f35407b0633646230caf7caa858dc41eab325c9e804a09bf0cb966ecc8",
		},
		{
			name: "stratified-binary-scc",
			yacc: `%token SELECT UNION EXCEPT INTERSECT NUM
%left UNION EXCEPT
%left INTERSECT
%%
select_clause:
    simple_select
    | '(' select_clause ')'
    ;
simple_select:
    SELECT NUM
    | select_clause UNION select_clause
    | select_clause EXCEPT select_clause
    | select_clause INTERSECT select_clause
    ;
%%
`,
			root:         "select_clause",
			choicePolicy: "longest",
			wantSHA256:   "3fc5ba4846a9f91ad819167edf44346736f61cc16988bc423a3be48e0d464feb",
		},
		{
			name: "mixed-join-scc",
			yacc: `%left CONDITIONLESS_JOIN
%left JOIN INNER CROSS NATURAL LEFT ON USING
%token ID
%%
table_ref:
    table_factor
    | joined_table
    ;
table_factor:
    ID
    | '(' table_ref ')'
    ;
joined_table:
    table_ref inner_join_type table_ref ON ID
    | table_ref inner_join_type table_ref USING '(' ID ')'
    | table_ref outer_join_type table_ref ON ID
    | table_ref inner_join_type table_ref %prec CONDITIONLESS_JOIN
    | table_ref natural_join_type table_factor
    ;
inner_join_type: JOIN | INNER JOIN | CROSS JOIN ;
outer_join_type: LEFT JOIN ;
natural_join_type: NATURAL JOIN ;
%%
`,
			root:         "table_ref",
			choicePolicy: "longest",
			wantSHA256:   "961ef4790b5f2d33587bb6d12294ba0705143d266d7630f3c11dc8cba9933337",
		},
		{
			name: "non-op-prec-alias-exclusion",
			yacc: `%token UPDATE SET AS IDENT NUM
%nonassoc SET
%nonassoc IDENT
%%
stmt: UPDATE rel_opt_alias SET IDENT '=' NUM ;
rel_opt_alias:
    IDENT %prec IDENT
    | IDENT IDENT
    | IDENT AS IDENT
    ;
%%
`,
			root:         "stmt",
			choicePolicy: "longest",
			wantSHA256:   "bd6866dfbfb71a11ebe44bacc52066d38e6b02043c86db423a3a0e38b84fb731",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.yacc)
			if err != nil {
				t.Fatalf("Parse(%s): %v", tc.name, err)
			}
			res, err := Convert(g, ConvertOptions{
				Roots:        []string{tc.root},
				ChoicePolicy: tc.choicePolicy,
			})
			if err != nil {
				t.Fatalf("Convert(%s): %v", tc.name, err)
			}
			got := SHA256Hex([]byte(res.Prosa))
			if got != tc.wantSHA256 {
				t.Fatalf("%s emitted Prosa SHA-256 mismatch:\n  got:  %s\n  want: %s\n--- prosa ---\n%s",
					tc.name, got, tc.wantSHA256, res.Prosa)
			}
		})
	}
}
