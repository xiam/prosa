package lemonimport

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const fallbackNames = `%fallback ID OTHER.
input ::= names.
names ::= ID.
names ::= names ID.
`

const fallbackNested = `%fallback ID OTHER.
input ::= LP items RP.
items ::= .
items ::= items LP items RP.
items ::= items ID.
`

func TestLemonListFallbackContinuations(t *testing.T) {
	type row struct {
		seq        string
		roles      string
		rootTokens string
		listTokens string
	}
	caller := strings.Replace(fallbackNames, "input ::= names.", "input ::= names OTHER.", 1)
	for _, tc := range []struct {
		name, grammar, watched string
		rows                   []row
	}{
		{"nested", fallbackNested, "items", []row{
			{"LP RP", "-", "LP@0:1 RP@1:2", ""},
			{"LP OTHER RP", "items@1:2", "LP@0:1 RP@2:3", "OTHER@1:2"},
			{"LP LP OTHER RP RP", "items@1:4 items@2:3", "LP@0:1 RP@4:5", "LP@1:2 RP@3:4 OTHER@2:3"},
			{"LP LP OTHER RP LP RP LP LP ID RP RP RP", "items@1:11 items@2:3 items@7:10 items@8:9", "LP@0:1 RP@11:12", "LP@1:2 RP@3:4 LP@4:5 RP@5:6 LP@6:7 RP@10:11 OTHER@2:3 LP@7:8 RP@9:10 ID@8:9"},
			{"LP OTHER", "", "", ""},
			{"LP RP RP", "", "", ""},
			{"LP LP OTHER RP", "", "", ""},
		}},
		{"names", fallbackNames, "names", []row{
			{"ID", "names@0:1", "", "ID@0:1"},
			{"OTHER", "names@0:1", "", "OTHER@0:1"},
			{"ID OTHER ID", "names@0:3", "", "ID@0:1 OTHER@1:2 ID@2:3"},
			{"", "", "", ""},
		}},
		{"caller", caller, "names", []row{
			{"ID OTHER", "names@0:1", "OTHER@1:2", "ID@0:1"},
			{"OTHER OTHER", "names@0:1", "OTHER@1:2", "OTHER@0:1"},
			{"ID ID OTHER", "names@0:2", "OTHER@2:3", "ID@0:1 ID@1:2"},
			{"", "", "", ""},
			{"ID", "", "", ""},
			{"OTHER", "", "", ""},
			{"ID OTHER ID", "", "", ""},
			{"ID OTHER OTHER", "", "", ""},
		}},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				result := contextualFallbackConversion(t, tc.grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
				var checks strings.Builder
				for _, row := range tc.rows {
					fmt.Fprintf(&checks, "checkRoles(t, %q, %q, %q)\n", row.seq, tc.watched, row.roles)
					if row.roles != "" {
						fmt.Fprintf(&checks, "checkListTokens(t, %q, %q, %q, %q)\n", row.seq, tc.watched, row.rootTokens, row.listTokens)
					}
				}
				runGeneratedGoTest(t, "exprtest", result.Prosa, "input", result.Report.ExternalTokens, policy,
					exprTreeHarness("input", "ID")+contextualRoleCheck+listCallerTokenCheck+
						"\nfunc TestListRoles(t *testing.T) {\n"+checks.String()+"}\n")
			})
		}
	}
}

const listCallerTokenCheck = `
func checkListTokens(t *testing.T, sequence, listKind, wantCaller, wantList string) {
	t.Helper()
	var items [][2]string
	for _, token := range strings.Fields(sequence) {
		items = append(items, [2]string{token, token})
	}
	root, err := parseSeq(t, items...)
	if err != nil || root == nil {
		t.Fatalf("%q: %v", sequence, err)
	}
	var callerTokens, listTokens []string
	for _, token := range root.tokens {
		callerTokens = append(callerTokens, fmt.Sprintf("%s@%d:%d", token.Kind, token.Span.Start, token.Span.End))
	}
	var visit func(*astNode)
	visit = func(node *astNode) {
		if node.kind == listKind {
			for _, token := range node.tokens {
				listTokens = append(listTokens, fmt.Sprintf("%s@%d:%d", token.Kind, token.Span.Start, token.Span.End))
			}
		}
		for _, child := range node.children {
			visit(child)
		}
	}
	visit(root)
	if got := strings.Join(callerTokens, " "); got != wantCaller {
		t.Errorf("%q: caller tokens %q, want %q", sequence, got, wantCaller)
	}
	if got := strings.Join(listTokens, " "); got != wantList {
		t.Errorf("%q: list tokens %q, want %q", sequence, got, wantList)
	}
}
`

func TestLemonListFallbackRefusesUnprovedContinuation(t *testing.T) {
	caller := strings.Replace(fallbackNames, "input ::= names.", "input ::= names ID.", 1)
	for _, tc := range []struct {
		name, grammar, diagnostic string
		rootOrders                [][]string
	}{
		{"blocked-nested-fallback", fallbackNested + "input ::= LP OTHER STOP.\n", "cannot reduce on OTHER: shift on OTHER", [][]string{{"input"}}},
		{"shared-shift", caller, "shares tail token ID with caller input", [][]string{{"input"}}},
		{"root-disagreement", strings.Replace(caller, "names ID.", "names OTHER.", 1), "incompatible effective members", [][]string{{"input", "names"}, {"names", "input"}}},
	} {
		for _, policy := range []string{"first", "longest"} {
			for _, roots := range tc.rootOrders {
				t.Run(tc.name+"/"+policy+"/"+strings.Join(roots, "+"), func(t *testing.T) {
					result, err := parseAndConvert(tc.grammar, ConvertOptions{Roots: roots, ChoicePolicy: policy})
					var sourceErr *SourceError
					if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "test.y" || sourceErr.Pos.Line == 0 ||
						!strings.Contains(sourceErr.Msg, tc.diagnostic) || result.Prosa != "" {
						t.Fatalf("expected source-located continuation refusal, got %v", err)
					}
				})
			}
		}
	}
}
