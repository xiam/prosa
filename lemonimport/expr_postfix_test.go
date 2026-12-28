package lemonimport

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const postfixHelperGrammar = `%right NOT.
%left IN.
input ::= expr.
expr ::= ID.
expr ::= expr op LP ID RP. [IN]
op ::= IN.
op ::= NOT IN.
`

const postfixHelperChoices = `%right NOT.
%left IN.
input ::= expr.
expr ::= ID.
expr ::= expr op LP args RP. [IN]
expr ::= expr op LP SELECT ID RP. [IN]
expr ::= expr op ID. [IN]
args ::= .
args ::= ID.
op ::= IN.
op ::= NOT IN.
`

func TestLemonPostfixHelperTails(t *testing.T) {
	precedence := "%left LOW.\n" + strings.Replace(postfixHelperChoices, "%left IN.", "%left MID.\n%left IN.", 1) +
		"expr ::= expr LOW expr.\nexpr ::= expr MID expr.\n"
	named := strings.NewReplacer("LP SELECT ID RP", "LP query RP", "expr op ID", "expr op target").Replace(postfixHelperChoices) +
		"query ::= SELECT ID.\ntarget ::= ID.\nop ::= IN DETAIL.\n"
	nonassoc := strings.Replace(postfixHelperChoices, "%left IN.", "%nonassoc MID.\n%left IN.", 1) +
		"expr ::= expr MID expr.\n"
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct {
			name, source string
			examples     [][2]string
		}{
			{"delimited", postfixHelperGrammar, [][2]string{
				{"a IN LP b RP", "IN(a;LP b RP)"},
				{"a NOT IN LP b RP", "NOT(a;IN LP b RP)"},
				{"a IN", ""},
				{"a NOT IN RP", ""},
				{"a IN LP b", ""},
				{"a IN LP RP", ""},
				{"a NOT LP b RP", ""},
				{"", ""},
			}},
			{"choices", postfixHelperChoices, [][2]string{
				{"a IN LP RP", "IN(a;LP RP)"},
				{"a IN LP SELECT b RP", "IN(a;LP SELECT b RP)"},
				{"a NOT IN b", "NOT(a;IN b)"},
				{"a IN LP b RP", "IN(a;LP b RP)"},
				{"a IN LP RP IN b", "IN(IN(a;LP RP);b)"},
				{"a IN LP SELECT RP", ""},
				{"a IN", ""},
				{"a NOT IN", ""},
				{"a IN LP SELECT b", ""},
				{"a IN LP", ""},
				{"a IN LP b RP RP", ""},
			}},
			{"precedence", precedence, [][2]string{
				{"a LOW b NOT IN c", "LOW(a,NOT(b;IN c))"},
				{"a MID b NOT IN LP c RP", "NOT(MID(a,b);IN LP c RP)"},
				{"a MID b IN LP c RP", "MID(a,IN(b;LP c RP))"},
				{"a NOT IN b LOW c", "LOW(NOT(a;IN b),c)"},
				{"a LOW b NOT IN LP SELECT c", ""},
			}},
			{"named-payloads-and-shared-helper-prefix", named, [][2]string{
				{"a IN DETAIL LP SELECT b RP", "IN(a;DETAIL LP SELECT b RP)"},
				{"a IN LP SELECT b RP", "IN(a;LP SELECT b RP)"},
				{"a IN DETAIL b", "IN(a;DETAIL b)"},
				{"a IN DETAIL LP RP", "IN(a;DETAIL LP RP)"},
				{"a IN DETAIL LP SELECT b", ""},
				{"a IN DETAIL", ""},
			}},
			{"nonassociative-neighbor", nonassoc, [][2]string{
				{"a MID b NOT IN c MID d", "MID(NOT(MID(a,b);IN c),d)"},
				{"a MID b IN c MID d", ""},
				{"a MID b MID c", ""},
			}},
		} {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				convert := func() (ConvertResult, []byte) {
					res, err := parseAndConvert(tc.source, ConvertOptions{ChoicePolicy: policy, Roots: []string{"input"}})
					if err != nil {
						t.Fatal(err)
					}
					if !res.Report.Compilable {
						t.Fatalf("expected compilable result, got %+v", res.Report)
					}
					bindings, err := GenerateTokenBindings(res.Report.ExternalTokens, policy)
					if err != nil {
						t.Fatal(err)
					}
					return res, bindings
				}
				a, ab := convert()
				b, bb := convert()
				if a.Prosa != b.Prosa || !bytes.Equal(ab, bb) {
					t.Fatal("fragment or bindings changed across conversions")
				}
				root := a.Report.Roots[0]
				harness := exprTreeHarness(root, "ID") + postfixHelperTreeChecks +
					fmt.Sprintf("\nvar examples = %#v\n", tc.examples)
				runGeneratedGoTest(t, "exprtest", a.Prosa, root, a.Report.ExternalTokens, policy, harness)
			})
		}
	}
}

func TestLemonPostfixHelperRefusals(t *testing.T) {
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct{ name, source, want string }{
			{"caller-shared-shift", postfixHelperGrammar + "input ::= expr IN FINAL.\n", "shares a shift on IN with input"},
			{"nullable-tail", strings.Replace(postfixHelperGrammar, "LP ID RP", "args", 1) + "args ::= .\nargs ::= ID.\n", "requires a consuming tail"},
			{"fallback-shift", "%fallback IN ALT.\n" + postfixHelperGrammar, "cannot receive %fallback"},
			{"tail-overlap", postfixHelperGrammar + "expr ::= expr op LP name FINAL. [IN]\nname ::= ID.\n", "overlap on ID"},
			{"missing-override", "%left LOW.\n" + strings.Replace(postfixHelperGrammar, " [IN]", "", 1) + "expr ::= expr LOW expr.\n", "explicit rule precedence"},
		} {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				res, err := parseAndConvert(tc.source, ConvertOptions{ChoicePolicy: policy, Roots: []string{"input"}})
				var sourceErr *SourceError
				if !errors.As(err, &sourceErr) || !strings.Contains(err.Error(), tc.want) || res.Prosa != "" {
					t.Fatalf("got %v and fragment %q, want source refusal containing %q", err, res.Prosa, tc.want)
				}
			})
		}
	}
}

const postfixHelperTreeChecks = `
func suffixTokens(n *astNode, suffix map[int]string) {
	for _, token := range n.tokens {
		suffix[token.Span.Start] = token.Text
	}
	for _, child := range n.children {
		suffixTokens(child, suffix)
	}
}

func renderPostfix(n *astNode) string {
	if len(n.fieldTok["operator"]) == 0 {
		if len(n.children) == 1 {
			return renderPostfix(n.children[0])
		}
		return showExpr(n)
	}
	operator := n.fieldTok["operator"][0]
	left := renderPostfix(n.fields["left"][0])
	if right := n.fields["right"]; len(right) == 1 {
		return fmt.Sprintf("%s(%s,%s)", operator.Text, left, renderPostfix(right[0]))
	}
	if operator.Text == "MID" && len(n.fields["suffix"]) == 1 {
		return fmt.Sprintf("%s(%s,%s)", operator.Text, left, renderPostfix(n.fields["suffix"][0]))
	}
	suffix := map[int]string{}
	for _, token := range n.fieldTok["suffix"] {
		suffix[token.Span.Start] = token.Text
	}
	for _, child := range n.fields["suffix"] {
		suffixTokens(child, suffix)
	}
	var ordered []string
	for i := operator.Span.End; i < operator.Span.End + len(suffix); i++ {
		ordered = append(ordered, suffix[i])
	}
	return fmt.Sprintf("%s(%s;%s)", operator.Text, left, strings.Join(ordered, " "))
}

func TestPostfixTrees(t *testing.T) {
	for _, tc := range examples {
		t.Run(tc[0], func(t *testing.T) {
			var tokens [][2]string
			for _, text := range strings.Fields(tc[0]) {
				kind := text
				if len(text) == 1 {
					kind = "ID"
				}
				tokens = append(tokens, [2]string{kind, text})
			}
			n, err := parseSeq(t, tokens...)
			if tc[1] == "" {
				if err == nil {
					t.Fatal("accepted incomplete or invalid input")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := renderPostfix(n); got != tc[1] {
				t.Fatalf("got %s, want %s", got, tc[1])
			}
		})
	}
}
`
