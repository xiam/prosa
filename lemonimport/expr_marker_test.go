package lemonimport

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const markerExpression = `%left SEP.
%right NEG.
%left RANGE.
expr ::= ID.
expr ::= expr SEP expr.
op ::= RANGE.
op ::= NEG RANGE.
expr ::= expr op expr SEP expr. [RANGE]
`

const markerOptionalExpression = `%left MATCH.
%right EXTRA.
expr ::= ID.
expr ::= expr op expr. [MATCH]
expr ::= expr op expr EXTRA expr. [MATCH]
op ::= MATCH.
`

func TestIndependentSuffixMarkers(t *testing.T) {
	type example struct{ input, grouping string }
	for _, tc := range []struct {
		name, grammar string
		cases         []example
	}{
		{
			name: "mandatory-class",
			grammar: `%token_class item ID|SEP.
input ::= USE expr.
input ::= BOX item.
` + markerExpression,
			cases: []example{
				{"BOX SEP", "-"}, {"BOX x", "-"}, {"BOX SEP x", ""},
				{"USE a RANGE b SEP c", "RANGE(a,b,c)"},
				{"USE a NEG RANGE b SEP c", "NEG_RANGE(a,b,c)"},
				{"USE a RANGE b SEP c SEP d", "SEP(RANGE(a,b,c),d)"},
				{"USE a SEP b RANGE c SEP d", "SEP(a,RANGE(b,c,d))"},
				{"USE a RANGE b RANGE c SEP d SEP e", "RANGE(a,RANGE(b,c,d),e)"},
				{"USE a RANGE b", ""}, {"USE a RANGE b SEP", ""},
			},
		},
		{
			name: "optional-class",
			grammar: `%token_class item ID|EXTRA.
input ::= USE expr.
input ::= BOX item.
` + markerOptionalExpression,
			cases: []example{
				{"BOX EXTRA", "-"}, {"USE a MATCH b", "MATCH(a,b)"},
				{"USE a MATCH b EXTRA c", "MATCH(a,b,c)"},
				{"USE a MATCH b EXTRA", ""}, {"BOX EXTRA x", ""},
			},
		},
		{
			name: "mandatory-direct",
			grammar: `input ::= USE expr.
input ::= FRAME RANGE ID pad SEP ID.
pad ::= BEFORE.
pad ::= .
` + markerExpression,
			cases: []example{
				{"FRAME RANGE a SEP b", "-"}, {"FRAME RANGE a BEFORE SEP b", "-"},
				{"USE a RANGE b SEP c SEP d", "SEP(RANGE(a,b,c),d)"},
				{"FRAME RANGE a", ""}, {"USE a RANGE b", ""},
			},
		},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				var examples strings.Builder
				fmt.Fprintln(&examples, "var examples = []struct{ input, grouping string }{")
				for _, ex := range tc.cases {
					fmt.Fprintf(&examples, "{%q, %q},\n", ex.input, ex.grouping)
				}
				fmt.Fprintln(&examples, "}")
				for _, roots := range [][]string{{"input", "expr"}, {"expr", "input"}} {
					opts := ConvertOptions{ChoicePolicy: policy, Roots: roots}
					convert := func() (ConvertResult, []byte) {
						t.Helper()
						res, err := parseAndConvert(tc.grammar, opts)
						if err != nil {
							t.Fatal(err)
						}
						bindings, err := GenerateTokenBindings(res.Report.ExternalTokens, policy)
						if err != nil {
							t.Fatal(err)
						}
						return res, bindings
					}
					res, bindings := convert()
					again, againBindings := convert()
					if res.Prosa != again.Prosa || !bytes.Equal(bindings, againBindings) {
						t.Fatalf("nondeterministic fragment or bindings for roots %v", roots)
					}
					runGeneratedGoTest(t, "exprtest", res.Prosa, "input", res.Report.ExternalTokens, policy, exprTreeHarness("input", "ID")+examples.String()+markerChecks)
				}
			})
		}
	}
}

const markerChecks = `
func markerGrouping(t *testing.T, n *astNode) string {
	t.Helper()
	s := n.fieldTok["operator"]
	if len(s) == 0 {
		return showExpr(n)
	}
	op := s[0].Text
	suffixTokens := n.fieldTok["suffix"]
	if op == "NEG" {
		if len(suffixTokens) == 0 || suffixTokens[0].Kind != "RANGE" {
			t.Errorf("NEG: expected RANGE after the lead, got %v", suffixTokens)
		}
		op = "NEG_RANGE"
	}
	args := []string{markerGrouping(t, n.fields["left"][0])}
	for _, child := range n.fields["right"] {
		args = append(args, markerGrouping(t, child))
	}
	operands := n.fields["suffix"]
	for _, child := range operands {
		args = append(args, markerGrouping(t, child))
	}
	if len(operands) == 2 {
		want := "SEP"
		if op == "MATCH" {
			want = "EXTRA"
		}
		last := operands[1].tokens
		found := false
		for _, tok := range suffixTokens {
			if string(tok.Kind) == want && tok.Span.End == last[0].Span.Start {
				found = true
			}
		}
		if !found {
			t.Errorf("operator %s: expected %s before the final suffix operand, got %v", op, want, suffixTokens)
		}
	}
	return fmt.Sprintf("%s(%s)", op, strings.Join(args, ","))
}

func TestMarkerRoles(t *testing.T) {
	for _, tc := range examples {
		var items [][2]string
		for _, text := range strings.Fields(tc.input) {
			kind := text
			if text == strings.ToLower(text) {
				kind = "ID"
			}
			items = append(items, [2]string{kind, text})
		}
		n, err := parseSeq(t, items...)
		if tc.grouping == "" {
			if err == nil {
				t.Errorf("accepted %q", tc.input)
			}
			continue
		}
		if err != nil || n == nil {
			t.Errorf("%q: %v", tc.input, err)
			continue
		}
		if tc.grouping == "-" {
			for i, item := range items {
				if item[0] != "SEP" && item[0] != "EXTRA" {
					continue
				}
				found := false
				for _, token := range n.tokens {
					if string(token.Kind) == item[0] && token.Span.Start == i && token.Span.End == i+1 {
						found = true
					}
				}
				if !found {
					t.Errorf("%q: marker %s at %d missing from caller tokens %v", tc.input, item[0], i, n.tokens)
				}
			}
			continue
		}
		if len(n.children) != 1 {
			t.Fatalf("%q: got %d expression children", tc.input, len(n.children))
		}
		if got := markerGrouping(t, n.children[0]); got != tc.grouping {
			t.Errorf("%q: want grouping %s, got %s", tc.input, tc.grouping, got)
		}
	}
}
`

func TestRejectCompetingSuffixMarkers(t *testing.T) {
	base := "%left LOW.\ninput ::= USE expr.\n" + strings.Replace(markerExpression, "expr ::= ID.", "expr ::= ID. [LOW]", 1)
	for _, tc := range []struct{ name, grammar, diagnostic string }{
		{"direct-caller", base + "other ::= USE expr SEP END.\n", "continuation of expr"},
		{"nullable-caller-class", base + "%token_class item ID|SEP.\nother ::= prefix tail.\nprefix ::= USE expr pad.\npad ::= . [LOW]\ntail ::= more item END.\nmore ::= .\n", "continuation of expr"},
		{"before-expression-goto", base + "other ::= USE expr.\nother ::= USE ID SEP END.\n", "blocks an expression reduction"},
		{"before-expression-goto-through-reductions", base + "%left HIGH.\nother ::= USE expr.\nother ::= USE ID pad more SEP END.\npad ::= . [HIGH]\nmore ::= .\n", "blocks an expression reduction"},
		{"optional-caller", "input ::= USE expr.\nother ::= USE expr EXTRA END.\n" + markerOptionalExpression, "continuation of expr"},
		{"fallback-source", base + "%fallback ID SEP.\nother ::= USE expr.\nother ::= BOX SEP.\n", "cannot participate in %fallback"},
		{"fallback-target", base + "%fallback SEP ALT.\nother ::= USE expr.\nother ::= BOX SEP.\n", "cannot participate in %fallback"},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				for _, roots := range [][]string{{"input", "other"}, {"other", "input"}} {
					_, err := parseAndConvert(tc.grammar, ConvertOptions{ChoicePolicy: policy, Roots: roots})
					if err == nil || !strings.HasPrefix(err.Error(), "test.y:") || !strings.Contains(err.Error(), tc.diagnostic) {
						t.Fatalf("roots %v: expected source error for %q, got %v", roots, tc.diagnostic, err)
					}
				}
			})
		}
	}
}
