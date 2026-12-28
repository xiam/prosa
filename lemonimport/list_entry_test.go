package lemonimport

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const emptyBaseList = `input ::= items.
items ::= .
items ::= items ITEM.
`

const nullableItemPrefix = `input ::= commands.
commands ::= command.
commands ::= commands command.
command ::= prefix KEY END.
prefix ::= .
prefix ::= START.
`

func TestLemonListEntryReductions(t *testing.T) {
	type row struct {
		seq, roles string
		rootTokens string
		listTokens string
	}
	for _, tc := range []struct {
		name, grammar, watched string
		rows                   []row
	}{
		{"empty-base", emptyBaseList, "items", []row{
			{"", "-", "", ""},
			{"ITEM", "items@0:1", "", "ITEM@0:1"},
			{"ITEM ITEM", "items@0:2", "", "ITEM@0:1 ITEM@1:2"},
		}},
		{"caller-terminator", strings.Replace(emptyBaseList, "input ::= items.", "input ::= items END.", 1), "items", []row{
			{"END", "-", "END@0:1", ""},
			{"ITEM END", "items@0:1", "END@1:2", "ITEM@0:1"},
			{"ITEM ITEM END", "items@0:2", "END@2:3", "ITEM@0:1 ITEM@1:2"},
			{"", "", "", ""},
			{"ITEM", "", "", ""},
			{"END ITEM", "", "", ""},
			{"ITEM END END", "", "", ""},
		}},
		{"nullable-prefix", nullableItemPrefix, "commands command prefix", []row{
			{"KEY END", "commands@0:2 command@0:2", "", ""},
			{"START KEY END KEY END", "commands@0:5 command@0:3 prefix@0:1 command@3:5", "", ""},
			{"KEY", "", "", ""},
			{"START END", "", "", ""},
		}},
		{"nullable-chain", strings.Replace(nullableItemPrefix, "prefix ::= .", "prefix ::= pad more.\npad ::= .\nmore ::= .", 1),
			"commands command prefix", []row{
				{"KEY END START KEY END", "commands@0:5 command@0:2 command@2:5 prefix@2:3", "", ""},
				{"START KEY END KEY", "", "", ""},
			}},
		{"recursive-caller", `input ::= bracket.
bracket ::= BEGIN bracket END.
bracket ::= items STOP.
items ::= .
items ::= items ITEM.
`, "bracket items", []row{
			{"STOP", "bracket@0:1", "", ""},
			{"ITEM STOP", "bracket@0:2 items@0:1", "", ""},
			{"ITEM ITEM STOP", "bracket@0:3 items@0:2", "", ""},
			{"BEGIN STOP END", "bracket@0:3 bracket@1:2", "", ""},
			{"BEGIN ITEM STOP END", "bracket@0:4 bracket@1:3 items@1:2", "", ""},
			{"BEGIN BEGIN ITEM ITEM STOP END END", "bracket@0:7 bracket@1:6 bracket@2:5 items@2:4", "", ""},
			{"BEGIN ITEM END", "", "", ""},
			{"BEGIN STOP", "", "", ""},
			{"ITEM", "", "", ""},
		}},
		{"disjoint-caller-alternative", `input ::= branch END.
branch ::= items.
branch ::= ROUTE SHORT.
branch ::= ROUTE LONG.
items ::= pad ITEM.
items ::= items OTHER.
pad ::= .
pad ::= START.
`, "branch items pad", []row{
			{"ITEM END", "branch@0:1 items@0:1", "", ""},
			{"START ITEM OTHER END", "branch@0:3 items@0:3 pad@0:1", "", ""},
			{"ROUTE SHORT END", "branch@0:2", "", ""},
			{"ROUTE LONG END", "branch@0:2", "", ""},
			{"ITEM EXTRA END", "", "", ""},
		}},
		{"existing-fallback-caller", `%fallback ITEM ALT.
input ::= branch END.
branch ::= items.
branch ::= MARK.
items ::= ITEM.
items ::= items ITEM.
`, "branch items", []row{
			{"ITEM ALT END", "branch@0:2 items@0:2", "", ""},
			{"ALT END", "branch@0:1 items@0:1", "", ""},
			{"MARK END", "branch@0:1", "", ""},
			{"END", "", "", ""},
		}},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				result := contextualFallbackConversion(t, tc.grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
				var checks strings.Builder
				for _, row := range tc.rows {
					fmt.Fprintf(&checks, "checkRoles(t, %q, %q, %q)\n", row.seq, tc.watched, row.roles)
					if tc.watched == "items" && row.roles != "" {
						fmt.Fprintf(&checks, "checkListTokens(t, %q, %q, %q, %q)\n", row.seq, tc.watched, row.rootTokens, row.listTokens)
					}
					if tc.name == "recursive-caller" && row.roles != "" {
						fmt.Fprintf(&checks, "checkStopOwner(t, %q, %d)\n", row.seq, slices.Index(strings.Fields(row.seq), "STOP"))
					}
				}
				runGeneratedGoTest(t, "exprtest", result.Prosa, "input", result.Report.ExternalTokens, policy,
					exprTreeHarness("input", "ITEM")+contextualRoleCheck+listCallerTokenCheck+recursiveListCallerCheck+
						"\nfunc TestListEntry(t *testing.T) {\n"+checks.String()+"}\n")
			})
		}
	}
}

const recursiveListCallerCheck = `
func checkStopOwner(t *testing.T, sequence string, position int) {
	t.Helper()
	var tokens [][2]string
	for _, token := range strings.Fields(sequence) {
		tokens = append(tokens, [2]string{token, token})
	}
	root, err := parseSeq(t, tokens...)
	if err != nil || root == nil {
		t.Fatalf("%q: %v", sequence, err)
	}
	var count int
	var visit func(*astNode)
	visit = func(node *astNode) {
		for _, token := range node.tokens {
			if token.Kind == "STOP" {
				count++
				if node.kind != "bracket" || token.Span.Start != position || token.Span.End != position+1 {
					t.Errorf("%q: STOP at %v belongs to %s, want bracket at %d:%d", sequence, token.Span, node.kind, position, position+1)
				}
			}
		}
		for _, child := range node.children {
			visit(child)
		}
	}
	visit(root)
	if count != 1 {
		t.Errorf("%q: found %d STOP tokens, want 1", sequence, count)
	}
}
`

func TestLemonListEntryRefusesUnprovedPath(t *testing.T) {
	blocked := `%left KEY.
%left HIGH.
input ::= prefix skip KEY STOP.
skip ::= . [HIGH]
` + nullableItemPrefix
	explicitError := strings.NewReplacer("%left KEY.\n%left HIGH.", "%nonassoc KEY.", "[HIGH]", "[KEY]").Replace(blocked)
	overlap := `input ::= items END.
items ::= .
items ::= items alpha.
items ::= items beta.
alpha ::= ITEM.
alpha ::= OTHER EXTRA.
beta ::= ITEM MORE.
beta ::= OTHER.
`
	helperOverlap := strings.Replace(overlap, "items ::= items alpha.\nitems ::= items beta.", "items ::= items element.\nelement ::= alpha.\nelement ::= beta.", 1)
	callerOverlap := `input ::= branch END.
branch ::= items.
branch ::= pad ITEM EXTRA.
items ::= pad ITEM.
items ::= items OTHER.
pad ::= .
pad ::= START.
`
	nullableCallerOverlap := strings.Replace(callerOverlap, "branch ::= items.\nbranch ::= pad ITEM EXTRA.",
		"branch ::= leading wrapper.\nbranch ::= leading pad ITEM EXTRA.\nwrapper ::= items.\nleading ::= .", 1)
	competingReduction := `%left LOW.
%left HIGH.
input ::= items END.
input ::= p q marker KEY BOGUS.
marker ::= . [HIGH]
items ::= top.
items ::= items SEP top.
top ::= p q a KEY.
top ::= p ALT.
p ::= .
q ::= .
a ::= . [LOW]
`
	for _, tc := range []struct {
		name, grammar, diagnostic string
	}{
		{"wrong-reduction", blocked, "reduction of skip"},
		{"explicit-error", explicitError, "explicit error on KEY"},
		{"furthest-reduction", competingReduction, "reduction of marker at test.y:5:1"},
		{"furthest-reduction-reversed", strings.Replace(competingReduction, "top ::= p q a KEY.\ntop ::= p ALT.", "top ::= p ALT.\ntop ::= p q a KEY.", 1), "reduction of marker at test.y:5:1"},
		{"shared-caller-token", strings.Replace(emptyBaseList, "input ::= items.", "input ::= items ITEM.", 1), "shares tokens [ITEM] with its caller"},
		{"overlapping-tails", overlap, "overlapping repeated alternatives on [ITEM OTHER]"},
		{"overlapping-tails-reversed", strings.Replace(overlap, "items ::= items alpha.\nitems ::= items beta.", "items ::= items beta.\nitems ::= items alpha.", 1), "overlapping repeated alternatives on [ITEM OTHER]"},
		{"overlapping-item-helper", helperOverlap, "list item rule element has overlapping alternatives on [ITEM OTHER]"},
		{"overlapping-item-helper-reversed", strings.Replace(helperOverlap, "element ::= alpha.\nelement ::= beta.", "element ::= beta.\nelement ::= alpha.", 1), "list item rule element has overlapping alternatives on [ITEM OTHER]"},
		{"overlapping-caller", callerOverlap, "list caller branch has overlapping alternatives on [ITEM START]"},
		{"overlapping-recursive-caller", callerOverlap + "branch ::= OPEN branch CLOSE.\n", "list caller branch has overlapping alternatives on [ITEM START]"},
		{"overlapping-transitive-nullable-caller", nullableCallerOverlap, "list caller branch has overlapping alternatives on [ITEM START]"},
		{"nullable-cycle", `%left LOW.
%left ITEM.
%left HIGH.
input ::= items.
items ::= row.
items ::= items row.
row ::= pad ITEM.
pad ::= loop. [LOW]
loop ::= pad. [HIGH]
loop ::= .
`, "conflicts with entering list rule items on token ITEM"},
		{"non-consuming-tail", `%left LOW.
%left ITEM.
%left HIGH.
input ::= items. [HIGH]
items ::= .
items ::= items pad.
items ::= items ITEM.
pad ::= . [LOW]
`, "nullable child conflict entering items"},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				result, err := parseAndConvert(tc.grammar, ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
				var sourceErr *SourceError
				if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "test.y" || sourceErr.Pos.Line == 0 ||
					!strings.Contains(sourceErr.Msg, tc.diagnostic) || result.Prosa != "" {
					t.Fatalf("expected a source-located refusal containing %q, got %v", tc.diagnostic, err)
				}
			})
		}
	}
}

func TestLemonListEntrySharesHelperProofs(t *testing.T) {
	const depth = 28
	var grammar strings.Builder
	grammar.WriteString(`%left LOW.
%left HIGH.
input ::= items END.
input ::= marker ITEM BOGUS.
marker ::= . [HIGH]
items ::= top.
items ::= items SEP top.
r0 ::= . [LOW]
r1 ::= r0 ITEM.
r1 ::= r0 ALT.
`)
	for level := 2; level <= depth; level++ {
		fmt.Fprintf(&grammar, "r%d ::= r%d A.\nr%d ::= r%d B.\n", level, level-1, level, level-1)
	}
	fmt.Fprintf(&grammar, "top ::= r%d.\n", depth)

	g, err := ParseWithOptions(grammar.String(), ParseOptions{Filename: "test.y"})
	if err != nil {
		t.Fatal(err)
	}
	lr, err := buildLRModel(g, "input")
	if err != nil {
		t.Fatal(err)
	}
	term := lr.termIndex["ITEM"]
	proof := newListEntryProof(lr, term)
	entered, witness := proof.reducesIntoListEntry(0, lr.syms[lr.symIndex["nt:items"]])
	action, hit := lr.actionAt(witness, term)
	if entered || !strings.Contains(lr.describeAction(witness, action, hit), "reduction of marker") {
		t.Fatalf("got entered=%t and %s, want the competing marker reduction", entered, lr.describeAction(witness, action, hit))
	}
	if visits := proof.evaluations; visits < depth || visits > len(lr.rules) || visits != len(proof.memo) {
		t.Fatalf("%d state/item evaluations, %d memo entries, %d original rules at depth %d", visits, len(proof.memo), len(lr.rules), depth)
	}

	for _, policy := range []string{"first", "longest"} {
		t.Run(policy, func(t *testing.T) {
			result, err := parseAndConvert(grammar.String(), ConvertOptions{Roots: []string{"input"}, ChoicePolicy: policy})
			var sourceErr *SourceError
			if !errors.As(err, &sourceErr) || sourceErr.Pos.File != "test.y" || sourceErr.Pos.Line == 0 ||
				!strings.Contains(sourceErr.Msg, "reduction of marker") || result.Prosa != "" {
				t.Fatalf("expected a source-located marker reduction refusal, got %v", err)
			}
		})
	}
}

func TestLemonListEntryMemoPreservesRuleReentryCheck(t *testing.T) {
	g, err := ParseWithOptions(nullableItemPrefix, ParseOptions{Filename: "test.y"})
	if err != nil {
		t.Fatal(err)
	}
	lr, err := buildLRModel(g, "input")
	if err != nil {
		t.Fatal(err)
	}
	proof := newListEntryProof(lr, lr.termIndex["KEY"])
	command := lr.rules[lr.ruleIndex["command"][0]]
	proved := proof.traceListEntryRule(0, command, 0)
	prefix := lr.ruleIndex["prefix"][0]
	if proved.action != actShift || !proved.rules[prefix] {
		t.Fatal("expected the command entry proof to use the empty prefix reduction")
	}
	proof.active[prefix] = true
	if got := proof.traceListEntryRule(0, command, 0); got.action != actNone {
		t.Fatal("cached proof used a rule already active in the current path")
	}
}
