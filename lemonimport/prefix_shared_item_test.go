package lemonimport

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const sharedPrefixItemGrammar = `input ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix expr.
expr ::= atom.
expr ::= LP expr RP.
expr ::= leader DOT ID.
atom ::= ID.
leader ::= ID.
`

func TestNullablePrefixSharedItem(t *testing.T) {
	const reversed = `expr ::= leader DOT ID.
expr ::= LP expr RP.
expr ::= atom.
`
	srcReversed := strings.Replace(sharedPrefixItemGrammar, "expr ::= atom.\nexpr ::= LP expr RP.\nexpr ::= leader DOT ID.\n", reversed, 1)
	const otherCalls = "other ::= SINGLE expr END.\nother ::= SINGLE expr STOP.\n"
	for _, policy := range []string{"first", "longest"} {
		for _, tc := range []struct {
			name, src string
			roots     []string
		}{
			{name: "written-order", src: sharedPrefixItemGrammar},
			{name: "reversed-arms", src: srcReversed},
			{name: "list-root-first", src: sharedPrefixItemGrammar + otherCalls, roots: []string{"input", "other"}},
			{name: "caller-root-first", src: sharedPrefixItemGrammar + otherCalls, roots: []string{"other", "input"}},
		} {
			t.Run(policy+"/"+tc.name, func(t *testing.T) {
				res := convertPrefixRepeatably(t, tc.src, ConvertOptions{ChoicePolicy: policy, Roots: tc.roots}, "items")
				for _, root := range res.Report.Roots {
					var accept, reject []string
					switch root {
					case "input":
						accept = []string{"ID", "ID DOT ID", "LP ID DOT ID RP COMMA ID", "LP LP ID RP RP COMMA ID DOT ID", "ID COMMA ID DOT ID"}
						reject = []string{"", "ID DOT", "ID ID", "LP ID DOT RP", "ID DOT COMMA ID", "ID COMMA ID DOT", "LP ID RP ID", "ID COMMA"}
					case "other":
						accept = []string{"SINGLE ID END", "SINGLE ID DOT ID STOP", "SINGLE LP ID DOT ID RP END"}
						reject = []string{"SINGLE ID DOT END", "SINGLE ID DOT STOP", "SINGLE LP ID DOT RP END", "SINGLE ID COMMA ID END", "SINGLE ID END STOP"}
					}
					harness := prefixTreeHarness(root, root) + fmt.Sprintf(sharedPrefixItemChecks, accept, root, reject)
					t.Run(root, func(t *testing.T) {
						runGeneratedGoTest(t, "prefixlist", res.Prosa, root, res.Report.ExternalTokens, policy, harness)
					})
				}
			})
		}
	}
}

func TestNullablePrefixSharedListArms(t *testing.T) {
	const src = `input ::= items.
prefix ::= .
prefix ::= items COMMA.
items ::= prefix atom.
items ::= prefix leader DOT ID.
atom ::= ID.
leader ::= ID.
`
	for _, policy := range []string{"first", "longest"} {
		t.Run(policy, func(t *testing.T) {
			res := convertPrefixRepeatably(t, src, ConvertOptions{ChoicePolicy: policy}, "items")
			verify := buildRecognitionHarness("recog", "input",
				[][]string{{"ID"}, {"ID", "DOT", "ID"}, {"ID", "DOT", "ID", "COMMA", "ID"}},
				[][]string{{"ID", "DOT"}, {"ID", "DOT", "COMMA", "ID"}, {"ID", "COMMA", "ID", "DOT"}},
			)
			runGeneratedGoTest(t, "recog", res.Prosa, "input", res.Report.ExternalTokens, policy, verify)
		})
	}
}

func TestNullablePrefixSharedItemRefusals(t *testing.T) {
	const caller = `%left LOW.
%left HIGH.
`
	competing := caller + strings.NewReplacer("atom ::= ID.", "atom ::= ID. [LOW]", "leader ::= ID.", "leader ::= ID. [HIGH]").Replace(sharedPrefixItemGrammar) +
		"other ::= SINGLE expr DOT END.\n"
	for _, tc := range []struct {
		name, src, want string
		roots           []string
	}{
		{"caller-discriminator", competing, "caller of expr competes for discriminator DOT under root other", []string{"input", "other"}},
		{"caller-discriminator-root-order", competing, "caller of expr competes for discriminator DOT under root other", []string{"other", "input"}},
		{"discriminator-fallback", "%fallback DOT ALSO.\n" + sharedPrefixItemGrammar, "fallback", nil},
		{"lead-fallback", "%fallback ID ALSO.\n" + sharedPrefixItemGrammar, "ALSO", nil},
		{"long-nullable-operand", strings.Replace(sharedPrefixItemGrammar, "DOT ID.", "DOT opt.", 1) + "opt ::= .\nopt ::= ID.\n", "nullable operand", nil},
		{"lead-without-unit-shift", strings.Replace(sharedPrefixItemGrammar, "leader ::= ID.", "leader ::= pad ID.\npad ::= .", 1), "conflict", nil},
		{"direct-versus-reducing-lead", strings.Replace(sharedPrefixItemGrammar, "expr ::= atom.", "expr ::= ID.", 1), "overlapping item alternatives in expr on ID", nil},
		{"ambiguous-return", sharedPrefixItemGrammar + "expr ::= copy.\ncopy ::= ID.\n", "unresolved Lemon reduce/reduce conflict", nil},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				g, err := ParseWithOptions(tc.src, ParseOptions{Filename: tc.name + ".y"})
				if err != nil {
					t.Fatal(err)
				}
				res, err := Convert(g, ConvertOptions{Roots: tc.roots, ChoicePolicy: policy})
				var located *SourceError
				if !errors.As(err, &located) || located.Pos.File != tc.name+".y" || located.Pos.Line <= 0 || located.Pos.Col <= 0 ||
					!strings.Contains(err.Error(), tc.want) || res.Prosa != "" {
					t.Fatalf("wanted source refusal containing %q, got %v", tc.want, err)
				}
			})
		}
	}
}

const sharedPrefixItemChecks = `
func TestSharedItemTrees(t *testing.T) {
	for _, words := range %#v {
		root, err := parse(t, words)
		if err != nil { t.Fatalf("rejected %%q: %%v", words, err) }
		end := 2 * len(strings.Fields(words))
		checkSpan(t, root, 0, end)
		if len(root.children) != 1 { t.Fatalf("unexpected children in %%q", words) }
		if %q == "other" {
			checkTokens(t, &node{tokens: root.tokens[:1]}, "SINGLE", 0)
			stop := strings.Fields(words)[end/2-1]
			checkTokens(t, &node{tokens: root.tokens[1:]}, stop, end-2)
			checkSharedExpr(t, root.children[0], strings.TrimSuffix(strings.TrimPrefix(words, "SINGLE "), " "+stop), 2, end-2)
			continue
		}
		if len(root.tokens) != 0 { t.Fatalf("unexpected root tokens %%v", root.tokens) }
		list := root.children[0]
		if list.env.Kind != "items" { t.Fatalf("want items, got %%s", list.env.Kind) }
		checkSpan(t, list, 0, end)
		items := strings.Split(words, " COMMA ")
		if len(list.children) != len(items) || len(list.tokens) != len(items)-1 {
			t.Fatalf("unexpected item or separator count in %%q", words)
		}
		start := 0
		for i, item := range items {
			stop := start + 2*len(strings.Fields(item))
			checkSharedExpr(t, list.children[i], item, start, stop)
			if i+1 < len(items) {
				checkTokens(t, &node{tokens: list.tokens[i:i+1]}, "COMMA", stop)
			}
			start = stop+2
		}
	}
	for _, words := range %#v {
		if _, err := parse(t, words); err == nil { t.Fatalf("accepted %%q", words) }
	}
}

func checkSharedExpr(t *testing.T, n *node, words string, start, end int) {
	t.Helper()
	if n.env.Kind != "expr_rule" || len(n.children) != 1 {
		t.Fatalf("want expression with one child in %%q, got %%+v", words, n)
	}
	checkSpan(t, n, start, end)
	child := n.children[0]
	switch words {
	case "ID":
		if child.env.Kind != "atom" { t.Fatalf("want atom, got %%s", child.env.Kind) }
		if len(n.tokens) != 0 { t.Fatalf("unexpected atom-arm tokens %%v", n.tokens) }
	case "ID DOT ID":
		if child.env.Kind != "leader" { t.Fatalf("want leader, got %%s", child.env.Kind) }
		checkTokens(t, n, "DOT ID", start+2)
	default:
		if !strings.HasPrefix(words, "LP ") || !strings.HasSuffix(words, " RP") || len(n.tokens) != 2 {
			t.Fatalf("want delimited expression, got %%q", words)
		}
		checkTokens(t, &node{tokens: n.tokens[:1]}, "LP", start)
		checkTokens(t, &node{tokens: n.tokens[1:]}, "RP", end-2)
		checkSharedExpr(t, child, strings.TrimSuffix(strings.TrimPrefix(words, "LP "), " RP"), start+2, end-2)
		return
	}
	checkSpan(t, child, start, start+2)
	checkTokens(t, child, "ID", start)
	if len(child.children) != 0 { t.Fatalf("unexpected children in %%+v", child) }
}
`
