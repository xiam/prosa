package lemonimport

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const recursivePrefixItemGrammar = `input ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= ID.
expr ::= LP expr RP.
`

func TestNullablePrefixRecursiveItem(t *testing.T) {
	const nested = "LP LP ID RP RP"
	const nullableBase = `input ::= items END.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= pad ID.
expr ::= ALT.
expr ::= LP expr RP.
pad ::= .
`
	// The combined case and both controls use the independent Lemon
	// recognition matrix from the integrated verification.
	const repeatedWrapper = `input ::= items END.
input ::= VIA wrapper END.
input ::= OTHER wrapper END.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= pad ID.
expr ::= LP expr RP.
pad ::= .
wrapper ::= expr.
wrapper ::= pad ALT.
`
	crossRootWrapper := strings.Replace(repeatedWrapper, "input ::= OTHER wrapper END.", "other ::= OTHER wrapper END.", 1)
	cases := []struct {
		name, src string
		lists     []string
		roots     []string
		root      string
		accept    []string
		reject    []string
		callerEnd bool
	}{
		{
			name: "combined", src: recursivePrefixItemGrammar, lists: []string{"items"},
			accept: []string{"ID", "LP ID RP", "ID COMMA LP ID RP", nested + " COMMA ID"},
			reject: []string{"", "ID COMMA", "LP ID", "LP ID COMMA ID RP", "ID COMMA COMMA ID", "LP RP", "LP LP ID RP"},
		},
		{
			name:   "expression-only",
			src:    "input ::= expr.\nexpr ::= ID.\nexpr ::= LP expr RP.\n",
			accept: []string{"ID", "LP ID RP", nested},
			reject: []string{"", "LP ID", "ID ID"},
		},
		{
			name: "acyclic-list", src: strings.Replace(recursivePrefixItemGrammar, "expr ::= LP expr RP.\n", "", 1), lists: []string{"items"},
			accept: []string{"ID", "ID COMMA ID"},
			reject: []string{"", "ID COMMA", "ID ID"},
		},
		{
			name: "caller-end", src: strings.Replace(recursivePrefixItemGrammar, "input ::= items.", "input ::= items END.", 1), lists: []string{"items"},
			accept:    []string{"ID END", "LP ID RP END", "ID COMMA LP ID RP END", nested + " COMMA ID END"},
			reject:    []string{"", "END", "ID", "ID COMMA END", "LP ID END", "ID END END", "LP ID RP COMMA COMMA ID END"},
			callerEnd: true,
		},
		{
			name: "nullable-base-prefix", src: nullableBase, lists: []string{"items"},
			accept:    []string{"ID END", "LP ID RP END", "ALT COMMA ID END", "ALT COMMA " + nested + " END"},
			reject:    []string{"END", "LP RP END", "ALT COMMA END", "ALT COMMA LP ID END"},
			callerEnd: true,
		},
		{
			name: "shared-recursive-item",
			src: strings.Replace(nullableBase, "input ::= items END.",
				"input ::= items END.\ninput ::= SINGLE expr END.\ninput ::= VIA wrapper END.", 1) + "wrapper ::= expr.\n",
			lists:     []string{"items"},
			accept:    []string{"ID END", "LP ID RP COMMA ID END", "SINGLE ID END", "SINGLE LP ID RP END", "VIA ID END"},
			reject:    []string{"ID COMMA END", "SINGLE ID COMMA ID END", "SINGLE LP ID END", "VIA END", "VIA ID END END"},
			callerEnd: true,
		},
		{
			name: "shared-item-across-roots", src: nullableBase + "other ::= SINGLE expr END.\n",
			roots: []string{"other", "input"}, lists: []string{"items"},
			accept:    []string{"SINGLE ID END", "SINGLE LP ID RP END"},
			reject:    []string{"ID END", "SINGLE ID COMMA ID END", "SINGLE LP ID END"},
			callerEnd: true,
		},
		{
			name: "repeated-shared-wrapper", src: repeatedWrapper, lists: []string{"items"},
			accept:    []string{"VIA ALT END", "OTHER ALT END", "VIA ID END", "OTHER LP ID RP END"},
			reject:    []string{"VIA ALT", "OTHER ALT COMMA ID END"},
			callerEnd: true,
		},
		{
			name: "reversed-shared-wrapper",
			src: strings.Replace(repeatedWrapper, "input ::= VIA wrapper END.\ninput ::= OTHER wrapper END.",
				"input ::= OTHER wrapper END.\ninput ::= VIA wrapper END.", 1),
			lists:     []string{"items"},
			accept:    []string{"VIA ALT END", "OTHER ALT END", "OTHER ID END", "VIA LP ID RP END"},
			reject:    []string{"OTHER ALT", "VIA ALT COMMA ID END"},
			callerEnd: true,
		},
		{
			name: "repeated-wrapper-second-root", src: crossRootWrapper, lists: []string{"items"},
			roots: []string{"input", "other"}, root: "other",
			accept: []string{"OTHER ALT END", "OTHER ID END"}, reject: []string{"OTHER ALT", "OTHER ALT COMMA ID END"},
			callerEnd: true,
		},
		{
			name: "repeated-wrapper-reversed-roots", src: crossRootWrapper, lists: []string{"items"},
			roots: []string{"other", "input"}, root: "input",
			accept: []string{"VIA ALT END", "VIA LP ID RP END"}, reject: []string{"VIA ALT", "VIA ALT COMMA ID END"},
			callerEnd: true,
		},
		{
			name: "cyclic-shared-wrapper", src: repeatedWrapper + "wrapper ::= BOX wrapper UNBOX.\n", lists: []string{"items"},
			accept:    []string{"ID END", "VIA ID END", "VIA ALT END", "OTHER ALT END", "VIA BOX ALT UNBOX END", "OTHER BOX BOX ALT UNBOX UNBOX END", "OTHER BOX ID UNBOX END"},
			reject:    []string{"VIA BOX ALT END", "OTHER BOX UNBOX END", "OTHER ALT COMMA ID END"},
			callerEnd: true,
		},
	}
	for _, policy := range []string{"longest", "first"} {
		for _, tc := range cases {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				res := convertPrefixRepeatably(t, tc.src, ConvertOptions{ChoicePolicy: policy, Roots: tc.roots}, tc.lists...)
				root := tc.root
				if root == "" {
					root = res.Report.Roots[0]
				}
				harness := prefixTreeHarness(root, root) + fmt.Sprintf(recursivePrefixItemChecks, tc.accept, len(tc.lists) > 0, tc.callerEnd, tc.reject)
				runGeneratedGoTest(t, "prefixlist", res.Prosa, root, res.Report.ExternalTokens, policy, harness)
			})
		}
	}
}

func TestNullablePrefixKeepsEmptyCallerAlternative(t *testing.T) {
	src := "%left ID.\n%left EMPTY.\n" + recursivePrefixItemGrammar + `input ::= MAYBE optional ID END.
input ::= OPT optional END.
optional ::= . [EMPTY]
optional ::= ID.
`
	for _, policy := range []string{"longest", "first"} {
		t.Run(policy, func(t *testing.T) {
			verifyGeneratedRecognition(t, src, ConvertOptions{ChoicePolicy: policy},
				[][]string{{"MAYBE", "ID", "END"}, {"LP", "ID", "RP"}, {"OPT", "ID", "END"}, {"OPT", "END"}},
				[][]string{{"MAYBE", "ID", "ID", "END"}, {"MAYBE", "END"}, {"OPT", "ID", "ID", "END"}},
			)
		})
	}
}

func TestNullablePrefixPreservesOtherNullableCallers(t *testing.T) {
	const src = `%left EMPTY.
%left ALT.
input ::= listroot.
input ::= other.
listroot ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= ID.
expr ::= LP expr RP.
other ::= wrap END.
other ::= MAYBE optional END.
wrap ::= BASE.
wrap ::= BOX optional ID wrap UNBOX.
wrap ::= BOX ALT ID wrap UNBOX.
optional ::= .
optional ::= pad ALT.
pad ::= . [EMPTY]
`
	for _, policy := range []string{"longest", "first"} {
		for _, roots := range [][]string{{"input"}, {"listroot", "other"}, {"other", "listroot"}} {
			t.Run(policy+"/"+strings.Join(roots, "-"), func(t *testing.T) {
				res := convertPrefixRepeatably(t, src, ConvertOptions{ChoicePolicy: policy, Roots: roots}, "items")
				root := "other"
				accept := [][]string{
					{"BOX", "ID", "BASE", "UNBOX", "END"},
					{"BOX", "ALT", "ID", "BASE", "UNBOX", "END"},
					{"MAYBE", "ALT", "END"},
					{"MAYBE", "END"},
				}
				if roots[0] == "input" {
					root = "input"
					accept = append(accept, []string{"LP", "ID", "RP", "COMMA", "ID"})
				}
				reject := [][]string{
					{"BOX", "ALT", "BASE", "UNBOX", "END"},
					{"BOX", "ID", "BASE", "END"},
					{"MAYBE", "ID", "END"},
					{"MAYBE", "ALT"},
				}
				harness := buildRecognitionHarness("recog", root, accept, reject)
				runGeneratedGoTest(t, "recog", res.Prosa, root, res.Report.ExternalTokens, policy, harness)
			})
		}
	}
}

func TestNullablePrefixRecursiveItemRefusals(t *testing.T) {
	const nullableCyclicCaller = `%left LOW.
%left ID.
%left HIGH.
%left BLOCK.
input ::= items.
input ::= MARK maybe ID|BLOCK END.
input ::= OTHER pad ID END.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= ID.
expr ::= LP expr RP.
maybe ::= empty.
maybe ::= pad ID.
maybe ::= BLOCK.
maybe ::= BOX maybe ID|BLOCK.
empty ::= . [HIGH]
pad ::= . [LOW]
`
	const competingReturn = `%left LOW.
%left RP.
input ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= ID. [LOW]
expr ::= ID RP MARK.
expr ::= LP expr RP.
`
	const competingEntry = `%left EMPTY.
%left ID.
input ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= pad ID.
expr ::= LP expr RP.
expr ::= LP ID MARK.
pad ::= . [EMPTY]
`
	for _, tc := range []struct {
		name, src, want string
	}{
		{"empty-recursion", strings.Replace(recursivePrefixItemGrammar, "LP expr RP", "expr", 1), "conflict"},
		{"nullable-helper", strings.Replace(recursivePrefixItemGrammar, "expr ::= ID.", "expr ::= .", 1), "nullable recursive item helper expr"},
		{"guarded-nullable-cyclic-caller", nullableCyclicCaller, "nullable child conflict entering maybe inside recursive rule maybe"},
		{"no-base", strings.Replace(recursivePrefixItemGrammar, "expr ::= ID.\n", "", 1), "recursive item helper expr has no base"},
		{"competing-separator", strings.Replace(recursivePrefixItemGrammar, "input ::= items.", "input ::= items COMMA END.", 1), "caller input of list items under root input competes for separator COMMA"},
		{"competing-return", competingReturn, "recursive return to expr under root input on RP"},
		{"competing-entry", competingEntry, "overlapping item alternatives in expr on ID"},
	} {
		for _, policy := range []string{"longest", "first"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				g, err := ParseWithOptions(tc.src, ParseOptions{Filename: tc.name + ".y"})
				if err != nil {
					t.Fatal(err)
				}
				res, err := Convert(g, ConvertOptions{ChoicePolicy: policy})
				var located *SourceError
				if !errors.As(err, &located) || located.Pos.File != tc.name+".y" || located.Pos.Line < 1 || located.Pos.Col < 1 ||
					!strings.Contains(err.Error(), tc.want) || res.Prosa != "" {
					t.Fatalf("wanted source refusal containing %q, got %v", tc.want, err)
				}
			})
		}
	}
}

const recursivePrefixItemChecks = `
func TestRecursiveItemTrees(t *testing.T) {
	for _, words := range %#v {
		root, err := parse(t, words)
		if err != nil { t.Fatalf("rejected %%q: %%v", words, err) }
		end := 2 * len(strings.Fields(words))
		checkSpan(t, root, 0, end)
		if len(root.children) != 1 { t.Fatalf("expected one child in %%q", words) }
		lead, item, _ := strings.Cut(words, " ")
		if lead == "SINGLE" || lead == "VIA" || lead == "OTHER" {
			if len(root.tokens) != 2 { t.Fatalf("expected two caller tokens in %%q", words) }
			checkTokens(t, &node{tokens: root.tokens[:1]}, lead, 0)
			checkTokens(t, &node{tokens: root.tokens[1:]}, "END", end-2)
			item = strings.TrimSuffix(item, " END")
			if lead == "VIA" || lead == "OTHER" {
				checkWrapper(t, root.children[0], item, 2, end-2)
			} else {
				checkExpression(t, root.children[0], item, 2, end-2)
			}
			continue
		}
		if %t {
			list := root.children[0]
			if list.env.Kind != "items" { t.Fatalf("expected items in %%q, got %%s", words, list.env.Kind) }
			if %t {
				end -= 2
				checkTokens(t, root, "END", end)
				words = strings.TrimSuffix(words, " END")
			} else if len(root.tokens) != 0 {
				t.Fatalf("unexpected caller tokens in %%q: %%v", words, root.tokens)
			}
			checkSpan(t, list, 0, end)
			items := strings.Split(words, " COMMA ")
			if len(list.children) != len(items) || len(list.tokens) != len(items)-1 {
				t.Fatalf("unexpected item or separator count in %%q", words)
			}
			start := 0
			for i, item := range items {
				stop := start + 2*len(strings.Fields(item))
				checkExpression(t, list.children[i], item, start, stop)
				if i+1 < len(items) {
					checkTokens(t, &node{tokens: []p.Token{list.tokens[i]}}, "COMMA", stop)
				}
				start = stop + 2
			}
		} else {
			checkExpression(t, root.children[0], words, 0, end)
		}
	}
	for _, words := range %#v {
		if _, err := parse(t, words); err == nil { t.Fatalf("accepted %%q", words) }
	}
}

func checkWrapper(t *testing.T, n *node, words string, start, end int) {
	t.Helper()
	if n.env.Kind != "wrapper" { t.Fatalf("expected wrapper in %%q", words) }
	checkSpan(t, n, start, end)
	if words == "ALT" {
		checkTokens(t, n, "ALT", start)
		if len(n.children) != 0 { t.Fatalf("unexpected wrapper children in %%q", words) }
		return
	}
	if len(n.children) != 1 { t.Fatalf("expected a wrapped child in %%q", words) }
	if inside, ok := strings.CutPrefix(words, "BOX "); ok {
		if len(n.tokens) != 2 { t.Fatalf("expected wrapper delimiters in %%q", words) }
		checkTokens(t, &node{tokens: n.tokens[:1]}, "BOX", start)
		checkTokens(t, &node{tokens: n.tokens[1:]}, "UNBOX", end-2)
		checkWrapper(t, n.children[0], strings.TrimSuffix(inside, " UNBOX"), start+2, end-2)
		return
	}
	checkExpression(t, n.children[0], words, start, end)
}

func checkExpression(t *testing.T, n *node, words string, start, end int) {
	t.Helper()
	if n.env.Kind != "expr_rule" { t.Fatalf("expected expr_rule, got %%s", n.env.Kind) }
	checkSpan(t, n, start, end)
	if words == "ID" || words == "ALT" {
		checkTokens(t, n, words, start)
		if len(n.children) != 0 { t.Fatalf("unexpected children in %%q", words) }
		return
	}
	if len(n.children) != 1 || len(n.tokens) != 2 { t.Fatalf("expected a wrapped expr in %%q", words) }
	checkTokens(t, &node{tokens: n.tokens[:1]}, "LP", start)
	checkTokens(t, &node{tokens: n.tokens[1:]}, "RP", end-2)
	checkExpression(t, n.children[0], strings.TrimSuffix(strings.TrimPrefix(words, "LP "), " RP"), start+2, end-2)
}
`
