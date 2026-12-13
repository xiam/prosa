package pegimport

import (
	"strings"
	"testing"
)

func TestParsePEP617Syntax(t *testing.T) {
	src := `# Leading comment
@class DemoParser
@subheader '''
/* multiline header */
typedef int demo_t;
'''
@trailer """
// footer
"""

# Rule with type annotation and (memo)
file[mod_ty] (memo):
    | a[asdl_stmt_seq*]=stmts ENDMARKER { make_file(a) }
    | ENDMARKER { empty_file() }

stmts[stmt_seq*]:
    | x=stmt !';' NL { single(x) }
    | ';'.stmt+ [';'] NL { multi() }

stmt:
    | 'kw' ~ NAME { /* brace } in comment */ cut_stmt("{not brace}") }
    | "soft" &&':' NAME / ('a' 'b')? 'a'
    | ('x' 'y')* 'z'+
    | &opener NAME
`
	g, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if len(g.Directives) != 3 {
		t.Fatalf("expected 3 directives, got %d: %+v", len(g.Directives), g.Directives)
	}
	if g.Directives[0].Name != "class" || g.Directives[0].Line != 2 {
		t.Fatalf("unexpected directive[0]: %+v", g.Directives[0])
	}
	if g.Directives[1].Name != "subheader" || g.Directives[1].Line != 3 {
		t.Fatalf("unexpected directive[1]: %+v", g.Directives[1])
	}
	if g.Directives[2].Name != "trailer" || g.Directives[2].Line != 7 {
		t.Fatalf("unexpected directive[2]: %+v", g.Directives[2])
	}

	if len(g.Rules) != 3 {
		t.Fatalf("expected 3 rules, got %d", len(g.Rules))
	}
	fileRule := g.ByName["file"]
	if fileRule == nil || fileRule.TypeAnnotation != "mod_ty" || !fileRule.Memo || fileRule.Line != 12 {
		t.Fatalf("unexpected file rule: %+v", fileRule)
	}
	if len(fileRule.Alternatives) != 2 {
		t.Fatalf("expected 2 alternatives in file, got %d", len(fileRule.Alternatives))
	}

	if g.StrippedActions != 5 {
		t.Fatalf("expected 5 stripped actions, got %d", g.StrippedActions)
	}
	if g.StrippedBareCaptures != 1 {
		t.Fatalf("expected 1 stripped bare capture, got %d", g.StrippedBareCaptures)
	}
	if g.StrippedAnnotatedCaptures != 1 {
		t.Fatalf("expected 1 stripped annotated capture, got %d", g.StrippedAnnotatedCaptures)
	}

	// Verify stmts alt 1 has gather ';' . stmt + followed by optional [';'] (NOT misparsed as capture).
	stmtsRule := g.ByName["stmts"]
	if stmtsRule == nil || len(stmtsRule.Alternatives) != 2 {
		t.Fatalf("unexpected stmts rule: %+v", stmtsRule)
	}
	alt1 := stmtsRule.Alternatives[1].Expr
	if alt1.Kind != ExprSequence || len(alt1.Items) != 3 {
		t.Fatalf("expected 3-item sequence in stmts alt 1, got %+v", alt1)
	}
	if alt1.Items[0].Kind != ExprGather {
		t.Fatalf("expected ExprGather at items[0], got %+v", alt1.Items[0])
	}
	if alt1.Items[1].Kind != ExprOptional {
		t.Fatalf("expected ExprOptional [';'] at items[1], got %+v", alt1.Items[1])
	}

	// Verify stmt retains ~ (cut), && (forced error), '/' ordered choice, and distinct '...' vs "..." literals.
	stmtRule := g.ByName["stmt"]
	if stmtRule == nil || len(stmtRule.Alternatives) != 5 {
		t.Fatalf("expected 5 alternatives in stmt (including '/' split), got %d", len(stmtRule.Alternatives))
	}
	// Alt 0: 'kw' ~ NAME
	s0 := stmtRule.Alternatives[0].Expr
	if s0.Kind != ExprSequence || len(s0.Items) != 3 {
		t.Fatalf("expected 3 items in stmt alt 0, got %+v", s0)
	}
	if s0.Items[0].Kind != ExprLiteral || s0.Items[0].Category != LiteralSingle || s0.Items[0].Value != "kw" {
		t.Fatalf("expected single-quoted 'kw', got %+v", s0.Items[0])
	}
	if s0.Items[1].Kind != ExprCut || s0.Items[1].Line != 21 {
		t.Fatalf("expected ExprCut on line 21, got %+v", s0.Items[1])
	}
	// Alt 1: "soft" &&':' NAME
	s1 := stmtRule.Alternatives[1].Expr
	if s1.Kind != ExprSequence || len(s1.Items) != 3 {
		t.Fatalf("expected 3 items in stmt alt 1, got %+v", s1)
	}
	if s1.Items[0].Kind != ExprLiteral || s1.Items[0].Category != LiteralDouble || s1.Items[0].Value != "soft" {
		t.Fatalf("expected double-quoted \"soft\", got %+v", s1.Items[0])
	}
	if s1.Items[1].Kind != ExprForcedError || s1.Items[1].Line != 22 {
		t.Fatalf("expected ExprForcedError on line 22, got %+v", s1.Items[1])
	}
	if s1.Items[1].Inner == nil || s1.Items[1].Inner.Kind != ExprLiteral || s1.Items[1].Inner.Value != ":" {
		t.Fatalf("expected ExprForcedError inner ':', got %+v", s1.Items[1].Inner)
	}
	// Alt 4: &opener NAME
	s4 := stmtRule.Alternatives[4].Expr
	if s4.Kind != ExprSequence || s4.Items[0].Kind != ExprLookaheadPos {
		t.Fatalf("expected ExprLookaheadPos in stmt alt 4, got %+v", s4)
	}
}

func TestParseIdentFollowedByOptionalNotCapture(t *testing.T) {
	// Ensure `foo [bar]` without '=' is sequence(foo, optional(bar)), NOT a capture.
	g, err := Parse("r: foo [bar] baz\n")
	if err != nil {
		t.Fatal(err)
	}
	if g.StrippedAnnotatedCaptures != 0 || g.StrippedBareCaptures != 0 {
		t.Fatalf("expected 0 captures, got bare=%d annotated=%d", g.StrippedBareCaptures, g.StrippedAnnotatedCaptures)
	}
	seq := g.ByName["r"].Alternatives[0].Expr
	if seq.Kind != ExprSequence || len(seq.Items) != 3 {
		t.Fatalf("expected 3-item sequence, got %+v", seq)
	}
	if seq.Items[0].Kind != ExprIdent || seq.Items[0].Name != "foo" {
		t.Fatalf("item 0: %+v", seq.Items[0])
	}
	if seq.Items[1].Kind != ExprOptional || seq.Items[1].Inner.Name != "bar" {
		t.Fatalf("item 1: %+v", seq.Items[1])
	}
	if seq.Items[2].Kind != ExprIdent || seq.Items[2].Name != "baz" {
		t.Fatalf("item 2: %+v", seq.Items[2])
	}
}

func TestParseRawAndTripleQuotedLiterals(t *testing.T) {
	// Adjacent raw prefix r'\n' -> single literal with 2-byte value `\n`.
	gRaw, err := Parse("start: r'\\n' ENDMARKER\n")
	if err != nil {
		t.Fatalf("Parse raw literal failed: %v", err)
	}
	seqRaw := gRaw.ByName["start"].Alternatives[0].Expr
	if seqRaw.Kind != ExprSequence || len(seqRaw.Items) != 2 {
		t.Fatalf("expected 2 items for r'\\n' ENDMARKER, got %+v", seqRaw)
	}
	if seqRaw.Items[0].Kind != ExprLiteral || seqRaw.Items[0].Category != LiteralSingle || seqRaw.Items[0].Value != `\n` {
		t.Fatalf("expected raw single literal `\\n`, got %+v", seqRaw.Items[0])
	}

	// Spaced `r '\n'` -> identifier `r` followed by decoded LF literal.
	gSpaced, err := Parse("start: r '\\n' ENDMARKER\n")
	if err != nil {
		t.Fatalf("Parse spaced ident + literal failed: %v", err)
	}
	seqSpaced := gSpaced.ByName["start"].Alternatives[0].Expr
	if seqSpaced.Kind != ExprSequence || len(seqSpaced.Items) != 3 {
		t.Fatalf("expected 3 items for `r '\\n' ENDMARKER`, got %+v", seqSpaced)
	}
	if seqSpaced.Items[0].Kind != ExprIdent || seqSpaced.Items[0].Name != "r" {
		t.Fatalf("expected ident r at item 0, got %+v", seqSpaced.Items[0])
	}
	if seqSpaced.Items[1].Kind != ExprLiteral || seqSpaced.Items[1].Category != LiteralSingle || seqSpaced.Items[1].Value != "\n" {
		t.Fatalf("expected decoded LF literal at item 1, got %+v", seqSpaced.Items[1])
	}

	// Triple-quoted single/double, raw double/triple, unicode prefix, and raw escapes.
	cases := []struct {
		name string
		src  string
		cat  LiteralCategory
		val  string
	}{
		{"triple_single", "start: '''a''' ENDMARKER\n", LiteralSingle, "a"},
		{"triple_double", "start: \"\"\"a\"\"\" ENDMARKER\n", LiteralDouble, "a"},
		{"raw_double", "start: R\"a\\tb\" ENDMARKER\n", LiteralDouble, `a\tb`},
		{"unicode_single", "start: u'\\u00e9' ENDMARKER\n", LiteralSingle, "é"},
		{"unicode_double", "start: U\"\\n\" ENDMARKER\n", LiteralDouble, "\n"},
		{"raw_triple_single", "start: r'''a\\nb''' ENDMARKER\n", LiteralSingle, `a\nb`},
		{"triple_multiline", "start: '''line1\nline2''' ENDMARKER\n", LiteralSingle, "line1\nline2"},
		{"triple_embedded_quotes", "start: \"\"\"a\"b\"\"c\"\"\" ENDMARKER\n", LiteralDouble, `a"b""c`},
		{"raw_escaped_quote", "start: r'a\\'b' ENDMARKER\n", LiteralSingle, `a\'b`},
		{"raw_even_backslashes", "start: r'a\\\\' ENDMARKER\n", LiteralSingle, `a\\`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatalf("Parse failed for %q: %v", tc.src, err)
			}
			seq := g.ByName["start"].Alternatives[0].Expr
			if seq.Kind != ExprSequence || len(seq.Items) != 2 {
				t.Fatalf("expected 2 items, got %+v", seq)
			}
			lit := seq.Items[0]
			if lit.Kind != ExprLiteral || lit.Category != tc.cat || lit.Value != tc.val {
				t.Fatalf("expected literal (%s, %q), got %+v", tc.cat, tc.val, lit)
			}
		})
	}
}

func TestParseActionFloorDivAndTripleQuotedStrings(t *testing.T) {
	cases := []struct {
		name         string
		src          string
		nextRuleLine int
	}{
		{
			name:         "floor_div_operator",
			src:          "start: 'a' ENDMARKER { 8 // 2 }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "triple_double_quoted_brace",
			src:          "start: 'a' ENDMARKER { \"\"\"a\" } b\"\"\" }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "triple_single_quoted_brace",
			src:          "start: 'a' ENDMARKER { '''a' } b''' }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "multiline_triple_quoted_action",
			src:          "start: 'a' ENDMARKER { \"\"\"a\n} b\"\"\" }\nfollow: 'b'\n",
			nextRuleLine: 3,
		},
		{
			name:         "interpolated_action_nested_same_quote_and_brace",
			src:          "start: 'a' { f\"{ \"} EXTRA #text\" }\" }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "interpolated_action_raw_backslash_before_brace",
			src:          "start: 'a' { rf\"\\{ \"} EXTRA\" }\" }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "interpolated_action_format_spec_hash_and_quote",
			src:          "start: 'a' { f\"{1:#x} {1:'<5} {x:{w}}\" }\nfollow: 'b'\n",
			nextRuleLine: 2,
		},
		{
			name:         "interpolated_action_nested_fstring_and_multiline_comment",
			src:          "start: 'a' { f\"{ f\"{ '}' }\" # }\n}\" }\nfollow: 'b'\n",
			nextRuleLine: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Parse(tc.src)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			if g.StrippedActions != 1 {
				t.Fatalf("expected 1 stripped action, got %d", g.StrippedActions)
			}
			follow := g.ByName["follow"]
			if follow == nil || follow.Line != tc.nextRuleLine {
				t.Fatalf("expected follow rule at line %d, got %+v", tc.nextRuleLine, follow)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"@\n",
		"@header '''unterminated\n",
		"r: 'unterminated\n",
		"r: '''unterminated\n",
		"r: '\\q'\n",
		"r: '\\N{LATIN SMALL LETTER E}'\n",
		"r: '\\uD800'\n",
		"r: '\\U00110000'\n",
		"r: '\\400'\n",
		"r: b'a'\n",
		"r: f'a'\n",
		"r: rb'a'\n",
		"r: FR\"a\"\n",
		"r: r'a\\'\n",
		"r: a { unterminated\n",
		"r: a { \"\"\"unterminated }\n",
		"r: a { /* unterminated }\n",
		"r: a.b\n", // gather missing '+'
		"r: (a | b\n",
		"r: [a\n",
		"r:\n", // no alternatives
		"r: a\nr: b\n",
	}
	for _, src := range bad {
		if _, err := Parse(src); err == nil {
			t.Errorf("expected parse error for %q, got nil", src)
		}
	}
	// Verify unsupported literal prefix reports its exact 1-based source line.
	if _, err := Parse("start: 'a'\nsecond: b'x'\n"); err == nil || !strings.Contains(err.Error(), "line 2:") {
		t.Fatalf("expected line 2 diagnostic for unsupported prefix, got %v", err)
	}
}
