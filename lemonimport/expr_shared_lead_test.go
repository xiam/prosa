package lemonimport

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const sharedInfixLeadGrammar = `%right NEG.
%left EQ.
%left STRONG.
input ::= expr.
expr ::= ID.
expr ::= expr STRONG expr.
expr ::= expr EQ expr.
expr ::= expr EQ NEG expr.
expr ::= expr EQ DETAIL LINK expr.
expr ::= expr EQ NEG DETAIL LINK expr. [STRONG]
`

const sharedHelperLeadGrammar = `%right NEG.
%left MATCH.
input ::= expr.
expr ::= ID.
expr ::= expr compare expr. [MATCH]
expr ::= expr NEG NIL.
compare ::= MATCH.
compare ::= NEG MATCH.
`

const sharedPostfixLeadGrammar = `%right STEP MORE.
input ::= expr.
expr ::= ID.
expr ::= expr MORE.
expr ::= expr STEP.
expr ::= expr STEP DETAIL.
expr ::= expr STEP DETAIL MORE END.
`

const independentGuardedGroups = `%right A B MARK.
input ::= expr.
expr ::= ID.
expr ::= expr MARK.
expr ::= expr A.
expr ::= expr A MARK END.
expr ::= expr B.
expr ::= expr B MARK END.
`

const guardedGroupWithHelper = `%right A MARK.
%right ACCESS.
input ::= expr.
expr ::= ID.
expr ::= expr MARK.
expr ::= expr A.
expr ::= expr A MARK END.
expr ::= expr accessor OPEN CLOSE. [ACCESS]
accessor ::= ACCESS.
`

const sharedSecondHelperToken = `%right LEAD.
input ::= expr.
expr ::= ID.
expr ::= expr LEAD PART OTHER.
expr ::= expr helper END. [LEAD]
helper ::= LEAD PART.
`

const sharedSecondTokenOfDistinctHelpers = `%right LEAD.
input ::= expr.
expr ::= ID.
expr ::= expr helper_a ALPHA. [LEAD]
expr ::= expr helper_b BETA. [LEAD]
helper_a ::= LEAD PART.
helper_b ::= LEAD PART.
`

const sharedNonassocPendingGrammar = `%nonassoc EQ.
input ::= expr.
expr ::= ID.
expr ::= expr EQ expr.
expr ::= expr EQ TAG expr.
`

const shortWithHelperExtension = `%right LEAD PART.
input ::= expr.
expr ::= ID.
expr ::= expr LEAD.
expr ::= expr PART.
expr ::= expr helper END. [LEAD]
helper ::= LEAD PART.
`

const independentBinaryRoleGrammar = `%left LEAD.
%nonassoc EQ.
%left HIGH.
input ::= expr.
expr ::= ID.
expr ::= expr LEAD ALPHA expr.
expr ::= expr LEAD BETA expr.
expr ::= expr EQ expr.
expr ::= expr HIGH expr.
`

const separatePostfixBesideSharedLead = `%left LOW.
%nonassoc EQ.
%left HIGH.
input ::= expr.
expr ::= ID.
expr ::= expr HIGH expr.
expr ::= expr HIGH OTHER expr.
expr ::= expr EQ expr.
expr ::= expr LOW.
`

const sharedMixedLeadGrammar = `%left OUTER.
%left SEP.
%right NEG.
%left EQ.
%left RANGE.
%left MATCH.
%left INDEX.
%left TIGHT.
%right EXTRA.
%token_class marker SEP|EXTRA.
input ::= expr.
input ::= FRAME marker ID.
expr ::= ID.
expr ::= expr OUTER expr.
expr ::= expr SEP expr.
expr ::= expr TIGHT expr.
expr ::= expr EQ expr.
expr ::= expr EQ NEG expr.
expr ::= expr EQ DETAIL LINK expr.
expr ::= expr EQ NEG DETAIL LINK expr.
expr ::= expr compare expr. [MATCH]
expr ::= expr compare expr EXTRA expr. [MATCH]
expr ::= expr spanop expr SEP expr. [RANGE]
expr ::= expr subscript OPEN args CLOSE. [INDEX]
expr ::= expr NEG NIL.
compare ::= MATCH.
compare ::= NEG MATCH.
spanop ::= RANGE.
spanop ::= NEG RANGE.
subscript ::= INDEX.
subscript ::= NEG INDEX.
args ::= .
args ::= ID.
`

func TestSharedOperatorLeads(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		roots        [][]string
		cases        [][2]string
	}{
		{"ordinary-infix", sharedInfixLeadGrammar, [][]string{{"input"}}, [][2]string{
			{"a EQ b", "EQ(a;b)"},
			{"a EQ NEG b", "EQ(a;NEG b)"},
			{"a EQ DETAIL LINK b", "EQ(a;DETAIL LINK b)"},
			{"a EQ NEG DETAIL LINK b", "EQ(a;NEG DETAIL LINK b)"},
			{"a EQ NEG b EQ DETAIL LINK c", "EQ(EQ(a;NEG b);DETAIL LINK c)"},
			{"a EQ DETAIL LINK b STRONG c", "EQ(a;DETAIL LINK STRONG(b,c))"},
			{"a EQ NEG DETAIL LINK b STRONG c", "STRONG(EQ(a;NEG DETAIL LINK b),c)"},
			{"", ""},
			{"a EQ", ""},
			{"a EQ NEG", ""},
			{"a EQ NEG DETAIL b", ""},
			{"a EQ DETAIL LINK", ""},
			{"a EQ NEG DETAIL LINK b c", ""},
		}},
		{"right-associative", strings.Replace(sharedInfixLeadGrammar, "%left EQ.", "%right EQ.", 1), [][]string{{"input"}}, [][2]string{
			{"a EQ NEG b EQ c", "EQ(a;NEG EQ(b;c))"},
			{"a EQ NEG DETAIL LINK b EQ c", "EQ(EQ(a;NEG DETAIL LINK b);c)"},
			{"a EQ NEG b EQ NEG DETAIL c", ""},
		}},
		{"nonassociative", strings.Replace(sharedInfixLeadGrammar, "%left EQ.", "%nonassoc EQ.", 1), [][]string{{"input"}}, [][2]string{
			{"a EQ NEG b STRONG c", "EQ(a;NEG STRONG(b,c))"},
			{"a EQ NEG DETAIL LINK b EQ c", "EQ(EQ(a;NEG DETAIL LINK b);c)"},
			{"a EQ NEG b EQ DETAIL LINK c", ""},
			{"a EQ b STRONG c EQ d", ""},
		}},
		{"uniform-fallback", "%fallback EQ CONTRAST.\n" + sharedInfixLeadGrammar, [][]string{{"input"}}, [][2]string{
			{"a CONTRAST b", "CONTRAST(a;b)"},
			{"a CONTRAST NEG DETAIL LINK b", "CONTRAST(a;NEG DETAIL LINK b)"},
			{"a CONTRAST NEG DETAIL b", ""},
		}},
		{"ordinary-and-infix-helper", sharedHelperLeadGrammar, [][]string{{"input"}}, [][2]string{
			{"a MATCH b", "MATCH(a;b)"},
			{"a NEG MATCH b", "NEG(a;MATCH b)"},
			{"a NEG NIL", "NEG(a;NIL)"},
			{"a MATCH b NEG NIL", "NEG(MATCH(a;b);NIL)"},
			{"a NEG", ""},
			{"a NEG MATCH", ""},
			{"a NEG NIL b", ""},
		}},
		{"short-and-extended-postfix", sharedPostfixLeadGrammar, [][]string{{"input"}}, [][2]string{
			{"a STEP", "STEP(a;)"},
			{"a STEP DETAIL", "STEP(a;DETAIL)"},
			{"a STEP DETAIL MORE END", "STEP(a;DETAIL MORE END)"},
			{"a MORE", "MORE(a;)"},
			{"a STEP MORE", "MORE(STEP(a;);)"},
			{"a STEP DETAIL MORE", ""},
			{"a STEP DETAIL MORE b", ""},
		}},
		{"independent-guarded-groups", independentGuardedGroups, [][]string{{"input"}}, [][2]string{
			{"a A", "A(a;)"},
			{"a B", "B(a;)"},
			{"a A MARK END", "A(a;MARK END)"},
			{"a B MARK END", "B(a;MARK END)"},
			{"a A B MARK END", "B(A(a;);MARK END)"},
			{"a A MARK", ""},
			{"a B MARK", ""},
			{"a A B MARK", ""},
		}},
		{"guarded-group-and-helper", guardedGroupWithHelper, [][]string{{"input"}}, [][2]string{
			{"a A", "A(a;)"},
			{"a A MARK END", "A(a;MARK END)"},
			{"a A ACCESS OPEN CLOSE", "ACCESS(A(a;);OPEN CLOSE)"},
			{"a ACCESS OPEN CLOSE A MARK END", "A(ACCESS(a;OPEN CLOSE);MARK END)"},
			{"a A MARK", ""},
			{"a A ACCESS OPEN", ""},
		}},
		{"ordinary-and-helper-second-token", sharedSecondHelperToken, [][]string{{"input"}}, [][2]string{
			{"a LEAD PART OTHER", "LEAD(a;PART OTHER)"},
			{"a LEAD PART END", "LEAD(a;PART END)"},
			{"a LEAD PART", ""},
			{"a LEAD END", ""},
		}},
		{"distinct-helpers-second-token", sharedSecondTokenOfDistinctHelpers, [][]string{{"input"}}, [][2]string{
			{"a LEAD PART ALPHA", "LEAD(a;PART ALPHA)"},
			{"a LEAD PART BETA", "LEAD(a;PART BETA)"},
			{"a LEAD PART", ""},
			{"a LEAD BETA", ""},
		}},
		{"pending-nonassoc-reduction", sharedNonassocPendingGrammar, [][]string{{"input"}}, [][2]string{
			{"a EQ b", "EQ(a;b)"},
			{"a EQ TAG b", "EQ(a;TAG b)"},
			{"a EQ b EQ c", "EQ(EQ(a;b);c)"},
			{"a EQ b EQ TAG c", "EQ(EQ(a;b);TAG c)"},
			{"a EQ TAG b EQ c", "EQ(EQ(a;TAG b);c)"},
			{"a EQ TAG b EQ TAG c", "EQ(EQ(a;TAG b);TAG c)"},
			{"a EQ TAG b EQ TAG", ""},
		}},
		{"live-nonassoc-error", strings.Replace(sharedNonassocPendingGrammar, "%nonassoc EQ.", "%nonassoc EQ.\n%left HIGH.", 1) + "expr ::= expr HIGH expr.\n", [][]string{{"input"}}, [][2]string{
			{"a EQ TAG b", "EQ(a;TAG b)"},
			{"a EQ TAG b HIGH c", "EQ(a;TAG HIGH(b,c))"},
			{"a EQ b EQ c", ""},
			{"a EQ b EQ TAG c", ""},
			{"a EQ TAG b EQ c", ""},
			{"a EQ TAG b EQ TAG c", ""},
		}},
		{"short-with-helper-extension", shortWithHelperExtension, [][]string{{"input"}}, [][2]string{
			{"a LEAD", "LEAD(a;)"},
			{"a PART", "PART(a;)"},
			{"a LEAD PART END", "LEAD(a;PART END)"},
			{"a LEAD PART", ""},
			{"a LEAD PART PART", ""},
		}},
		{"short-with-inlined-extension", strings.Replace(shortWithHelperExtension, "expr ::= expr helper END. [LEAD]\nhelper ::= LEAD PART.\n", "expr ::= expr LEAD PART END.\n", 1), [][]string{{"input"}}, [][2]string{
			{"a LEAD", "LEAD(a;)"},
			{"a PART", "PART(a;)"},
			{"a LEAD PART END", "LEAD(a;PART END)"},
			{"a LEAD PART", ""},
			{"a LEAD PART PART", ""},
		}},
		{"pending-nonassoc-prefix", sharedNonassocPendingGrammar + "expr ::= PREFIX expr. [EQ]\n", [][]string{{"input"}}, [][2]string{
			{"PREFIX a", "PREFIX(a)"},
			{"PREFIX a EQ b", "EQ(PREFIX(a);b)"},
			{"PREFIX a EQ TAG b", "EQ(PREFIX(a);TAG b)"},
			{"PREFIX a EQ TAG b EQ c", "EQ(EQ(PREFIX(a);TAG b);c)"},
			{"PREFIX a EQ TAG", ""},
		}},
		{"live-nonassoc-prefix-error", strings.Replace(sharedNonassocPendingGrammar, "%nonassoc EQ.", "%nonassoc EQ.\n%left HIGH.", 1) + "expr ::= PREFIX expr. [EQ]\nexpr ::= expr HIGH expr.\n", [][]string{{"input"}}, [][2]string{
			{"PREFIX a", "PREFIX(a)"},
			{"PREFIX a HIGH b", "PREFIX(HIGH(a,b))"},
			{"PREFIX a EQ b", ""},
			{"PREFIX a EQ TAG b", ""},
		}},
		{"independent-binary-role", independentBinaryRoleGrammar, [][]string{{"input"}}, [][2]string{
			{"a EQ b HIGH c", "EQ(a,HIGH(b,c))"},
			{"a EQ b LEAD ALPHA c EQ d", "LEAD(EQ(a,b);ALPHA EQ(c,d))"},
			{"a LEAD BETA b EQ c", "LEAD(a;BETA EQ(b,c))"},
			{"a EQ b EQ c", ""},
		}},
		{"independent-binary-needs-local-guard", strings.Replace(independentBinaryRoleGrammar, "expr ::= expr LEAD ALPHA expr.", "expr ::= expr LEAD ALPHA expr. [HIGH]", 1), [][]string{{"input"}}, [][2]string{
			{"a EQ b LEAD ALPHA c EQ d", "EQ(LEAD(EQ(a;b);ALPHA c);d)"},
			{"a LEAD BETA b EQ c", "LEAD(a;BETA EQ(b;c))"},
			{"a EQ b EQ c", ""},
		}},
		{"weaker-separate-postfix", separatePostfixBesideSharedLead, [][]string{{"input"}}, [][2]string{
			{"a EQ b LOW EQ c", "EQ(LOW(EQ(a;b););c)"},
			{"a HIGH OTHER b", "HIGH(a;OTHER b)"},
			{"a EQ b EQ c", ""},
		}},
		{"same-tier-separate-postfix", strings.Replace(separatePostfixBesideSharedLead, "%left LOW.\n%nonassoc EQ.", "%nonassoc LOW EQ.", 1), [][]string{{"input"}}, [][2]string{
			{"a LOW EQ b", "EQ(LOW(a;);b)"},
			{"a EQ b LOW", ""},
			{"a EQ b EQ c", ""},
		}},
		{"weaker-separate-split-infix", strings.Replace(separatePostfixBesideSharedLead, "expr ::= expr LOW.", "expr ::= expr LOW expr. [HIGH]", 1), [][]string{{"input"}}, [][2]string{
			{"a EQ b LOW c EQ d", "EQ(LOW(EQ(a;b);c);d)"},
			{"a EQ b EQ c", ""},
		}},
		{"weaker-separate-native-infix", strings.Replace(separatePostfixBesideSharedLead, "expr ::= expr LOW.", "expr ::= expr LOW expr.", 1), [][]string{{"input"}}, [][2]string{
			{"a EQ b LOW c EQ d", "LOW(EQ(a,b),EQ(c,d))"},
			{"a EQ b EQ c", ""},
		}},
		{"mixed", sharedMixedLeadGrammar, [][]string{{"input", "expr"}, {"expr", "input"}}, [][2]string{
			{"a NEG NIL", "NEG(a;NIL)"},
			{"a NEG MATCH b EXTRA c", "NEG(a;MATCH b EXTRA c)"},
			{"a NEG MATCH b", "NEG(a;MATCH b)"},
			{"a NEG RANGE b SEP c", "NEG(a;RANGE b SEP c)"},
			{"a NEG INDEX OPEN CLOSE", "NEG(a;INDEX OPEN CLOSE)"},
			{"a INDEX OPEN b CLOSE", "INDEX(a;OPEN b CLOSE)"},
			{"a EQ b", "EQ(a;b)"},
			{"a EQ NEG b", "EQ(a;NEG b)"},
			{"a EQ DETAIL LINK b", "EQ(a;DETAIL LINK b)"},
			{"a EQ NEG DETAIL LINK b", "EQ(a;NEG DETAIL LINK b)"},
			{"a OUTER b NEG RANGE c TIGHT d SEP e", "OUTER(a,NEG(b;RANGE TIGHT(c,d) SEP e))"},
			{"a EQ b NEG INDEX OPEN CLOSE", "NEG(EQ(a;b);INDEX OPEN CLOSE)"},
			{"a EQ b INDEX OPEN c CLOSE", "EQ(a;INDEX(b;OPEN c CLOSE))"},
			{"a NEG RANGE b SEP c SEP d", "SEP(NEG(a;RANGE b SEP c),d)"},
			{"a RANGE b RANGE c SEP d SEP e", "RANGE(a;RANGE(b;c SEP d) SEP e)"},
			{"FRAME EXTRA a", "FRAME EXTRA a"},
			{"FRAME SEP a", "FRAME SEP a"},
			{"a NEG", ""},
			{"a NEG MATCH b EXTRA", ""},
			{"a NEG RANGE b", ""},
			{"a NEG RANGE b SEP", ""},
			{"a NEG INDEX OPEN", ""},
			{"a NEG INDEX OPEN b", ""},
			{"a EQ NEG DETAIL b", ""},
			{"a EQ NEG DETAIL LINK b c", ""},
		}},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				for _, roots := range tc.roots {
					convert := func() (ConvertResult, []byte) {
						t.Helper()
						res, err := parseAndConvert(tc.source, ConvertOptions{ChoicePolicy: policy, Roots: roots})
						if err != nil {
							t.Fatal(err)
						}
						if !res.Report.Compilable {
							t.Fatalf("expected compilable conversion, got %+v", res.Report)
						}
						bindings, err := GenerateTokenBindings(res.Report.ExternalTokens, policy)
						if err != nil {
							t.Fatal(err)
						}
						return res, bindings
					}
					res, bindings := convert()
					repeated, repeatedBindings := convert()
					if res.Prosa != repeated.Prosa || !bytes.Equal(bindings, repeatedBindings) {
						t.Fatalf("fragment or bindings changed across conversions for roots %v", roots)
					}
					harness := exprTreeHarness("input", "ID") + sharedLeadTreeChecks + fmt.Sprintf("\nvar examples = %#v\n", tc.cases)
					if tc.name == "independent-binary-role" {
						harness += independentBinaryFields
					}
					runGeneratedGoTest(t, "exprtest", res.Prosa, "input", res.Report.ExternalTokens, policy, harness)
				}
			})
		}
	}
}

func TestSharedOperatorLeadRefusals(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"caller-continuation", "%left MARKER_PREC.\n" + sharedInfixLeadGrammar + "input ::= expr marker EQ END.\nmarker ::= . [MARKER_PREC]\n", "overlaps shared operator lead EQ"},
		{"blocked-operand", "%left ATOM_PREC.\n" + strings.Replace(sharedInfixLeadGrammar, "expr ::= ID.", "expr ::= ID. [ATOM_PREC]", 1) + "input ::= ID EQ ID END.\n", "priority of shared operator lead EQ"},
		{"operand-continues-on-extension", sharedInfixLeadGrammar + "expr ::= DETAIL.\n", "overlaps expr"},
		{"same-tail", sharedInfixLeadGrammar + "%left OTHER.\nexpr ::= expr EQ NEG expr. [OTHER]\n", "cannot preserve the original reduction"},
		{"fallback-caller-overlap", "%fallback ID NEG.\n" + sharedHelperLeadGrammar, "cannot participate in %fallback"},
		{"postfix-helper-overlap", sharedMixedLeadGrammar + "expr ::= expr NEG INDEX OPEN args CLOSE. [INDEX]\n", "unresolved Lemon shift/reduce conflict"},
		{"nonassoc-prefix-fallback", "%fallback EQ OTHER.\n" + independentBinaryRoleGrammar + "expr ::= PREFIX expr. [EQ]\n", "%fallback on FOLLOW(expr) token OTHER"},
		{"blocked-bare-extension", strings.Replace(sharedPostfixLeadGrammar, "%right STEP MORE.", "%left STEP MORE.", 1), "cannot shift continuation MORE"},
	} {
		for _, policy := range []string{"first", "longest"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				res, err := parseAndConvert(tc.source, ConvertOptions{ChoicePolicy: policy, Roots: []string{"input"}})
				var sourceErr *SourceError
				if !errors.As(err, &sourceErr) || !strings.Contains(err.Error(), tc.want) || res.Prosa != "" {
					t.Fatalf("got %v and fragment %q, want source refusal containing %q", err, res.Prosa, tc.want)
				}
			})
		}
	}
}

const sharedLeadTreeChecks = `
func collectSpans(n *astNode, spans map[int]p.Token) {
	for _, tok := range n.tokens {
		spans[tok.Span.Start] = tok
	}
	for _, tokens := range n.fieldTok {
		for _, tok := range tokens {
			spans[tok.Span.Start] = tok
		}
	}
	for _, child := range n.children {
		collectSpans(child, spans)
	}
}

func renderShared(n *astNode, size int) string {
	if len(n.fieldTok["operator"]) == 0 {
		if len(n.children) == 1 {
			child := n.children[0]
			if len(n.tokens) == 0 {
				return renderShared(child, size)
			}
			if n.tokens[0].Kind == "PREFIX" {
				spans := map[int]p.Token{}
				collectSpans(child, spans)
				if _, belongsToChild := spans[n.tokens[0].Span.Start]; !belongsToChild {
					return fmt.Sprintf("%s(%s)", n.tokens[0].Text, renderShared(child, size))
				}
			}
		}
		spans := map[int]p.Token{}
		collectSpans(n, spans)
		var parts []string
		for i := 0; i < size; i++ {
			if tok, ok := spans[i]; ok {
				parts = append(parts, tok.Text)
			}
		}
		return strings.Join(parts, " ")
	}
	op := n.fieldTok["operator"][0]
	left := renderShared(n.fields["left"][0], size)
	if right := n.fields["right"]; len(right) == 1 {
		return fmt.Sprintf("%s(%s,%s)", op.Text, left, renderShared(right[0], size))
	}
	parts := map[int]string{}
	for _, tok := range n.fieldTok["suffix"] {
		parts[tok.Span.Start] = tok.Text
	}
	for _, child := range n.fields["suffix"] {
		spans := map[int]p.Token{}
		collectSpans(child, spans)
		start := size
		for i := range spans {
			delete(parts, i)
			if i < start {
				start = i
			}
		}
		parts[start] = renderShared(child, size)
	}
	var suffix []string
	for i := op.Span.End; i < size; i++ {
		if part, ok := parts[i]; ok {
			suffix = append(suffix, part)
		}
	}
	return fmt.Sprintf("%s(%s;%s)", op.Text, left, strings.Join(suffix, " "))
}

func TestSharedLeadTrees(t *testing.T) {
	for _, ex := range examples {
		t.Run(ex[0], func(t *testing.T) {
			var items [][2]string
			for _, text := range strings.Fields(ex[0]) {
				kind := text
				if strings.ToLower(text) == text {
					kind = "ID"
				}
				items = append(items, [2]string{kind, text})
			}
			n, err := parseSeq(t, items...)
			if ex[1] == "" {
				if err == nil {
					t.Fatal("accepted an incomplete or invalid continuation")
				}
				return
			}
			if err != nil || n == nil {
				t.Fatalf("expected a complete tree, got %v (%v)", n, err)
			}
			spans := map[int]p.Token{}
			collectSpans(n, spans)
			for i, item := range items {
				if tok := spans[i]; string(tok.Kind) != item[0] || tok.Text != item[1] ||
					tok.Span.Start != i || tok.Span.End != i+1 {
					t.Errorf("token %d got %+v, want %v at [%d,%d)", i, tok, item, i, i+1)
				}
			}
			if got := renderShared(n, len(items)); got != ex[1] {
				t.Fatalf("got %s, want %s", got, ex[1])
			}
		})
	}
}
`

const independentBinaryFields = `
func TestIndependentBinaryFields(t *testing.T) {
	n, err := parseSeq(t, [2]string{"ID", "a"}, [2]string{"EQ", "EQ"}, [2]string{"ID", "b"}, [2]string{"HIGH", "HIGH"}, [2]string{"ID", "c"})
	if err != nil || n == nil {
		t.Fatalf("expected a complete tree, got %v (%v)", n, err)
	}
	for len(n.fieldTok["operator"]) == 0 && len(n.children) == 1 {
		n = n.children[0]
	}
	if n.kind != "expr_Infix_1" || len(n.fields["right"]) != 1 || len(n.fields["suffix"]) != 0 {
		t.Fatalf("expected the native EQ kind and right operand, got %s with fields %v", n.kind, n.fields)
	}
}
`
