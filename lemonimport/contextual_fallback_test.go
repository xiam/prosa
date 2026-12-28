package lemonimport

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const recursiveItemFallbackGrammar = `%fallback ID KEY.
input ::= body.
body ::= WITH items END.
body ::= START items END.
body ::= START KEY END.
items ::= item.
items ::= items COMMA item.
item ::= ID AS LP body RP.
`

func TestContextualFallbackEntries(t *testing.T) {
	const atom = `%fallback ID CURRENT.
%left PLUS.
input ::= SELECT expr.
input ::= FRAME bound.
bound ::= expr PRECEDING.
bound ::= CURRENT ROW.
expr ::= ID.
expr ::= expr PLUS expr.
`
	const unbounded = `%fallback ID UNBOUNDED.
%left PLUS.
input ::= SELECT expr.
input ::= FRAME bound.
bound ::= expr PRECEDING.
bound ::= UNBOUNDED PRECEDING.
expr ::= ID.
expr ::= expr PLUS expr.
`
	const parenthesized = `%fallback ID WITH.
%left PLUS.
input ::= SELECT expr.
input ::= LP expr RP.
input ::= LP query RP.
query ::= WITH ID SELECT expr.
expr ::= expr PLUS expr.
expr ::= ID.
`

	type row struct {
		tokens string
		roles  string
	}
	atomRows := []row{
		{"SELECT CURRENT", "expr__atom@1:2"},
		{"FRAME CURRENT ROW", "bound@1:3"},
		{"FRAME ID PRECEDING", "bound@1:3 expr__atom@1:2"},
		{"FRAME CURRENT PRECEDING", ""},
		{"FRAME CURRENT", ""},
		{"", ""},
	}
	exprRows := []row{
		{"ID", "expr__atom@0:1"},
		{"CURRENT", "expr__atom@0:1"},
		{"CURRENT PLUS ID", "expr__atom@0:1 expr__atom@2:3"},
		{"CURRENT ROW", ""},
		{"", ""},
	}
	recursiveRows := []row{
		{"WITH KEY AS LP START KEY END RP END", "item@1:8"},
		{"START KEY END", "-"},
		{"START ID AS LP START KEY END RP END", "item@1:8"},
		{"START ID AS LP START KEY END RP COMMA KEY AS LP START KEY END RP END", "item@1:8 item@9:16"},
		{"START KEY AS LP START KEY END RP END", ""},
		{"START KEY", ""},
		{"", ""},
	}

	for _, tc := range []struct {
		name, grammar, secondRoot, roles string
		input, standalone                []row
	}{
		{"atom", atom, "expr", "bound expr__atom", atomRows, exprRows},
		{"unbounded", unbounded, "", "bound expr__atom", []row{
			{"SELECT UNBOUNDED", "expr__atom@1:2"},
			{"FRAME UNBOUNDED PRECEDING", "bound@1:3"},
			{"FRAME ID PRECEDING", "bound@1:3 expr__atom@1:2"},
			{"FRAME UNBOUNDED PLUS ID PRECEDING", ""},
			{"FRAME UNBOUNDED", ""},
		}, nil},
		{"parenthesized", parenthesized, "", "query expr__atom", []row{
			{"SELECT WITH", "expr__atom@1:2"},
			{"LP WITH ID SELECT ID RP", "query@1:5 expr__atom@4:5"},
			{"LP ID RP", "expr__atom@1:2"},
			{"LP WITH RP", ""},
			{"LP WITH ID RP", ""},
		}, nil},
		{"recursive", recursiveItemFallbackGrammar, "item", "item", recursiveRows, []row{
			{"KEY AS LP START KEY END RP", "item@0:7"},
			{"KEY AS LP START KEY END", ""},
			{"", ""},
		}},
		{"nullable-enclosing", strings.Replace(atom, "FRAME bound.", "FRAME outer.\nouter ::= before bound after.\nbefore ::= .\nafter ::= .", 1), "", "bound expr__atom", atomRows, nil},
		{"nullable-before-override", `%fallback ID CURRENT.
%left PLUS.
input ::= SELECT expr.
input ::= FRAME marker expr PRECEDING.
input ::= FRAME CURRENT ROW.
marker ::= .
expr ::= ID.
expr ::= expr PLUS expr.
`, "", "expr__atom", []row{
			{"SELECT CURRENT", "expr__atom@1:2"},
			{"FRAME CURRENT ROW", "-"},
			{"FRAME ID PRECEDING", "expr__atom@1:2"},
			{"FRAME CURRENT PRECEDING", ""},
			{"FRAME CURRENT", ""},
		}, nil},
		{"explicit-error-chain", `%nonassoc MID.
%left ID.
%fallback ID MID.
%fallback MID KEY.
input ::= prefix MID A.
input ::= OPEN MID C.
input ::= OPEN ID B.
input ::= TAKE ID.
prefix ::= OPEN. [MID]
`, "", "input", []row{
			{"OPEN ID B", "input@0:3"},
			{"TAKE MID", "input@0:2"},
			{"TAKE KEY", "input@0:2"},
			{"OPEN MID B", ""},
			{"OPEN KEY B", ""},
			{"OPEN KEY A", ""},
			{"OPEN KEY C", ""},
		}, nil},
		{"chain", strings.Replace(atom, "%fallback ID CURRENT.", "%fallback ID MID.\n%fallback MID CURRENT.", 1), "", "bound expr__atom", append(append([]row(nil), atomRows...),
			row{"SELECT MID", "expr__atom@1:2"},
			row{"FRAME MID PRECEDING", "bound@1:3 expr__atom@1:2"}), nil},
	} {
		for _, policy := range []string{"first", "longest"} {
			rootOrders := [][]string{{"input"}}
			if tc.secondRoot != "" {
				rootOrders = append(rootOrders, []string{"input", tc.secondRoot}, []string{tc.secondRoot, "input"})
			}
			for _, roots := range rootOrders {
				t.Run(tc.name+"/"+policy+"/"+strings.Join(roots, "+"), func(t *testing.T) {
					result := contextualFallbackConversion(t, tc.grammar, ConvertOptions{Roots: roots, ChoicePolicy: policy})
					for _, original := range roots {
						rows := tc.input
						if original != "input" {
							rows = tc.standalone
						}
						var checks strings.Builder
						for _, r := range rows {
							fmt.Fprintf(&checks, "checkRoles(t, %q, %q, %q)\n", r.tokens, tc.roles, r.roles)
						}
						root := mappedName(result.Report.SanitizedNames, original)
						runGeneratedGoTest(t, "exprtest", result.Prosa, root, result.Report.ExternalTokens, policy,
							exprTreeHarness(root, "ID")+contextualRoleCheck+"\nfunc TestContextualRoles(t *testing.T) {\n"+checks.String()+"}\n")
					}
				})
			}
		}
	}
}

func contextualFallbackConversion(t *testing.T, grammar string, opts ConvertOptions) ConvertResult {
	t.Helper()
	convert := func() (ConvertResult, []byte) {
		t.Helper()
		result, err := parseAndConvert(grammar, opts)
		if err != nil {
			t.Fatal(err)
		}
		bindings, err := GenerateTokenBindings(result.Report.ExternalTokens, opts.ChoicePolicy)
		if err != nil {
			t.Fatal(err)
		}
		return result, bindings
	}
	first, firstBindings := convert()
	second, secondBindings := convert()
	if first.Prosa != second.Prosa || !bytes.Equal(firstBindings, secondBindings) {
		t.Fatal("repeated conversion changed the fragment or bindings")
	}
	return first
}

const contextualRoleCheck = `
func checkRoles(t *testing.T, sequence, watched, want string) {
	t.Helper()
	var items [][2]string
	for _, token := range strings.Fields(sequence) {
		items = append(items, [2]string{token, token})
	}
	root, err := parseSeq(t, items...)
	if want == "" {
		if err == nil {
			t.Errorf("%q: accepted invalid input", sequence)
		}
		return
	}
	if err != nil || root == nil {
		t.Errorf("%q: %v", sequence, err)
		return
	}
	var roleSpans []string
	var visit func(*astNode) (int, int)
	visit = func(n *astNode) (int, int) {
		start, end := len(items), 0
		for _, tok := range n.tokens {
			start = min(start, tok.Span.Start)
			end = max(end, tok.Span.End)
		}
		slot := len(roleSpans)
		match := strings.Contains(" "+watched+" ", " "+n.kind+" ")
		if match {
			roleSpans = append(roleSpans, "")
		}
		for _, child := range n.children {
			from, to := visit(child)
			start, end = min(start, from), max(end, to)
		}
		if match {
			roleSpans[slot] = fmt.Sprintf("%s@%d:%d", n.kind, start, end)
		}
		return start, end
	}
	start, end := visit(root)
	if start != 0 || end != len(items) {
		t.Errorf("%q: root span %d:%d, want 0:%d", sequence, start, end, len(items))
	}
	got := strings.Join(roleSpans, " ")
	if got == "" {
		got = "-"
	}
	if got != want {
		t.Errorf("%q: roles %q, want %q", sequence, got, want)
	}
}
`

func TestContextualFallbackRefusesUnprovedEntry(t *testing.T) {
	for _, tc := range []struct {
		name, grammar, diagnostic string
	}{
		{"indirect-override", `%fallback ID MID.
%fallback MID KEY.
%left PLUS.
input ::= A expr.
input ::= B expr END.
input ::= B MID OTHER.
expr ::= ID.
expr ::= expr PLUS expr.
`, "%fallback on KEY"},
		{"embedded-expression", `%fallback ID KEY.
%left PLUS.
input ::= SELECT expr.
expr ::= ID.
expr ::= LP expr RP.
expr ::= LP KEY TAG.
expr ::= expr PLUS expr.
`, "winning action shift on KEY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, policy := range []string{"first", "longest"} {
				for _, roots := range [][]string{{"input", "expr"}, {"expr", "input"}} {
					result, err := parseAndConvert(tc.grammar, ConvertOptions{Roots: roots, ChoicePolicy: policy})
					var sourceErr *SourceError
					if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "test.y" || sourceErr.Pos.Line == 0 ||
						!strings.Contains(sourceErr.Msg, tc.diagnostic) || result.Prosa != "" {
						t.Fatalf("policy %s, roots %v: expected source-located fallback refusal, got %v", policy, roots, err)
					}
				}
			}
		})
	}
}

func TestContextualFallbackKeepsCallerSeparatorOverlap(t *testing.T) {
	grammar := strings.Replace(recursiveItemFallbackGrammar, "START items END.", "START items COMMA END.", 1)
	for _, policy := range []string{"first", "longest"} {
		t.Run(policy, func(t *testing.T) {
			result, err := parseAndConvert(grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
			if len(result.Report.GreedyOverlaps) != 1 {
				t.Fatalf("expected the original caller overlap, got %+v (%v)", result.Report.GreedyOverlaps, err)
			}
			overlap := result.Report.GreedyOverlaps[0]
			if overlap.Rule != "items" || overlap.Kind != "list" || len(overlap.Tokens) != 1 || overlap.Tokens[0] != "COMMA" {
				t.Fatalf("unexpected overlap %+v", overlap)
			}
			if policy == "first" {
				if err == nil || result.Prosa != "" {
					t.Fatalf("expected refusal on a genuine caller separator overlap, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			verifyGeneratedRecognition(t, grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy},
				[][]string{
					{"START", "ID", "AS", "LP", "START", "KEY", "END", "RP", "COMMA", "END"},
					{"START", "KEY", "END"},
				}, [][]string{
					{"START", "ID", "AS", "LP", "START", "KEY", "END", "RP", "END"},
					{"START", "KEY", "AS", "LP", "START", "KEY", "END", "RP", "COMMA", "END"},
				})
		})
	}
}

func TestContextualFallbackRefusesCallerItemAfterSeparator(t *testing.T) {
	const grammar = `%fallback ID KEY.
input ::= A items END.
input ::= B items COMMA item STOP.
input ::= B KEY END.
items ::= item.
items ::= items COMMA item.
item ::= ID AS.
`
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct {
			name, grammar, longestDiagnostic string
		}{
			{"caller-item", grammar, "continuation after shared separator COMMA"},
			{"shared-item-terminal", strings.Replace(grammar, "COMMA item STOP", "COMMA ID AS STOP", 1), "both shift ID after separator COMMA"},
		} {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				result, err := parseAndConvert(tc.grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
				if err == nil || result.Prosa != "" {
					t.Fatalf("expected refusal on a caller-owned item after COMMA, got %v", err)
				}
				if policy == "first" {
					if !strings.Contains(err.Error(), "greedy overlaps=[{items list [COMMA]}]") {
						t.Fatalf("expected original first-choice overlap refusal, got %v", err)
					}
					return
				}
				var sourceErr *SourceError
				if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "test.y" || sourceErr.Pos.Line != 3 ||
					!strings.Contains(sourceErr.Msg, tc.longestDiagnostic) {
					t.Fatalf("expected source-located longest-choice refusal, got %v", err)
				}
			})
		}
	}
	t.Run("disjoint-caller-terminal", func(t *testing.T) {
		safe := strings.Replace(grammar, "COMMA item STOP", "COMMA STOP", 1)
		verifyGeneratedRecognition(t, safe, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: "longest"},
			[][]string{
				{"A", "KEY", "AS", "COMMA", "KEY", "AS", "END"},
				{"B", "KEY", "END"},
				{"B", "ID", "AS", "COMMA", "KEY", "AS", "COMMA", "STOP"},
			}, [][]string{
				{"B", "KEY", "AS", "COMMA", "KEY", "AS", "STOP"},
				{"B", "ID", "AS", "COMMA", "KEY", "AS", "STOP"},
			})
	})
}
