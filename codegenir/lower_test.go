package codegenir_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/codegenir"
	"github.com/xiam/prosa/fragments"
)

func loadProgram(t *testing.T, src string) *fragments.Program {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "grammar.prosa")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	prog, err := fragments.Compile(path, fragments.Options{})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return prog
}

func TestLowerStandaloneExprAnyofAndRecursiveList(t *testing.T) {
	src := `language Demo
skip ws = " "+
token num = [0-9]+
token id = [a-z]+

root doc = stmt
node stmt = items | ambig | calc
node items = items "," id | id
anyof ambig = id | num
node callTail = items ")"
expr calc = {
  atom num;
  prefix 30 "-";
  infix left 10 "+";
  infix right 20 "^";
  postfix 40 "(" tail callTail;
}
`
	prog := loadProgram(t, src)
	mod, err := codegenir.Lower(prog, codegenir.Options{
		Mode:         codegenir.ModeStandalone,
		ChoicePolicy: codegenir.ChoiceFirst,
		Budgets: codegenir.Budgets{
			DefaultLookahead: 2,
			MaxInputBytes:    1024,
			MaxTokenBytes:    128,
		},
	})
	if err != nil {
		t.Fatalf("Lower: %v", err)
	}
	if mod.Entry == nil || mod.Entry.Name != "doc" {
		t.Fatalf("Entry = %+v, want doc", mod.Entry)
	}
	if !mod.HasSkips || !mod.HasAnyof {
		t.Fatalf("HasSkips=%v HasAnyof=%v, want both true", mod.HasSkips, mod.HasAnyof)
	}
	if mod.Budgets.MaxInputBytes != 1024 || mod.Budgets.MaxTokenBytes != 128 {
		t.Fatalf("Budgets = %+v, want 1024/128", mod.Budgets)
	}

	// Verify recursive list lowering.
	if len(mod.RecursiveLists) != 1 {
		t.Fatalf("RecursiveLists len = %d, want 1", len(mod.RecursiveLists))
	}
	var itemsRule *codegenir.Rule
	var ambigRule *codegenir.Rule
	var calcRule *codegenir.Rule
	for i := range mod.Rules {
		switch mod.Rules[i].Symbol.Name {
		case "items":
			itemsRule = &mod.Rules[i]
		case "ambig":
			ambigRule = &mod.Rules[i]
		case "calc":
			calcRule = &mod.Rules[i]
		}
	}
	if itemsRule == nil || itemsRule.RecursiveList == nil || itemsRule.RecursiveList.SeparatorText != "," {
		t.Fatalf("itemsRule = %+v, want lowered recursive list with ','", itemsRule)
	}
	if itemsRule.Body == nil || itemsRule.Body.Kind != codegenir.ExprSequence {
		t.Fatalf("itemsRule.Body = %+v, want sequence", itemsRule.Body)
	}
	if ambigRule == nil || ambigRule.Anyof == nil || len(ambigRule.Anyof.Alternatives) != 2 {
		t.Fatalf("ambigRule = %+v, want 2 anyof alternatives", ambigRule)
	}
	if calcRule == nil || calcRule.Expr == nil || len(calcRule.Expr.Operators) != 4 {
		t.Fatalf("calcRule = %+v, want 4 expr operators", calcRule)
	}
	if calcRule.Expr.Operators[0].Form != codegenir.OpPrefix || calcRule.Expr.Operators[0].Power != 30 {
		t.Fatalf("op[0] = %+v, want prefix 30", calcRule.Expr.Operators[0])
	}
	if calcRule.Expr.Operators[1].Form != codegenir.OpInfix || calcRule.Expr.Operators[1].Assoc != codegenir.AssocLeft {
		t.Fatalf("op[1] = %+v, want infix left", calcRule.Expr.Operators[1])
	}
	if calcRule.Expr.Operators[2].Form != codegenir.OpInfix || calcRule.Expr.Operators[2].Assoc != codegenir.AssocRight {
		t.Fatalf("op[2] = %+v, want infix right", calcRule.Expr.Operators[2])
	}
	if calcRule.Expr.Operators[3].Form != codegenir.OpPostfix || calcRule.Expr.Operators[3].Tail == nil {
		t.Fatalf("op[3] = %+v, want postfix with tail", calcRule.Expr.Operators[3])
	}
	if calcRule.Lookahead != 2 {
		t.Fatalf("calcRule.Lookahead = %d, want 2 from Budgets.DefaultLookahead", calcRule.Lookahead)
	}
}

func TestLowerRefusalsPreserveSourceLocation(t *testing.T) {
	t.Run("unknown-entry", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{EntryRule: "missing"})
		var entryErr *codegenir.EntryRuleError
		if !errors.As(err, &entryErr) {
			t.Fatalf("err = %T (%v), want *codegenir.EntryRuleError", err, err)
		}
	})

	t.Run("anyof-entry-refused", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = a\nanyof amb = a | a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{EntryRule: "amb"})
		var entryErr *codegenir.EntryRuleError
		var diag *fragments.Diagnostic
		if !errors.As(err, &entryErr) || !errors.As(err, &diag) {
			t.Fatalf("err = %T (%v), want EntryRuleError wrapping Diagnostic", err, err)
		}
		if diag.Line != 4 {
			t.Fatalf("diag.Line = %d, want 4", diag.Line)
		}
	})

	t.Run("longest-reaches-anyof-refused", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = amb | a\nanyof amb = a | a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{ChoicePolicy: codegenir.ChoiceLongest})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "cannot reach anyof") {
			t.Fatalf("err = %v, want Diagnostic about longest reaching anyof", err)
		}
		if diag.Line != 3 {
			t.Fatalf("diag.Line = %d, want 3", diag.Line)
		}
	})

	t.Run("invalid-choice-policy", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{ChoicePolicy: "bogus"})
		if err == nil || !strings.Contains(err.Error(), "invalid choice policy") {
			t.Fatalf("err = %v, want invalid choice policy", err)
		}
	})

	t.Run("unsafe-recursive-list-continuation", func(t *testing.T) {
		src := `language Demo
token Name = [a-z]+
root Entry = List "," Name
node List = List "," Name | Name
`
		prog := loadProgram(t, src)
		_, err := codegenir.Lower(prog, codegenir.Options{})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "caller continuation may match separator") {
			t.Fatalf("err = %v, want Diagnostic about unsafe recursive list continuation", err)
		}
		if diag.Line != 3 {
			t.Fatalf("diag.Line = %d, want 3", diag.Line)
		}
	})

	t.Run("nullable-recursive-list-item", func(t *testing.T) {
		src := `language Demo
token Name = [a-z]+
root Entry = List
node Opt = Name?
node List = List "," Opt | Opt
`
		prog := loadProgram(t, src)
		_, err := codegenir.Lower(prog, codegenir.Options{})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "base item must consume at least one token") {
			t.Fatalf("err = %v, want Diagnostic about nullable recursive list item", err)
		}
		if diag.Line != 5 {
			t.Fatalf("diag.Line = %d, want 5", diag.Line)
		}
	})

	t.Run("invalid-rule-choice-policy", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{
			RulePolicies: map[fragments.Identity]codegenir.RulePolicy{
				prog.Selected.ID: {ChoicePolicy: "typo"},
			},
		})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "invalid choice policy") {
			t.Fatalf("err = %v, want Diagnostic about invalid rule choice policy", err)
		}
		if diag.Line != 3 {
			t.Fatalf("diag.Line = %d, want 3", diag.Line)
		}
	})

	t.Run("negative-rule-lookahead", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\nroot doc = a\n")
		_, err := codegenir.Lower(prog, codegenir.Options{
			RulePolicies: map[fragments.Identity]codegenir.RulePolicy{
				prog.Selected.ID: {Lookahead: -1},
			},
		})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "lookahead must be nonnegative") {
			t.Fatalf("err = %v, want Diagnostic about negative lookahead", err)
		}
		if diag.Line != 3 {
			t.Fatalf("diag.Line = %d, want 3", diag.Line)
		}
	})

	t.Run("longest-with-global-unbounded-lookahead-refused", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\ntoken b = \"b\"\nroot doc = a | b\n")
		_, err := codegenir.Lower(prog, codegenir.Options{
			ChoicePolicy: codegenir.ChoiceLongest,
			Budgets:      codegenir.Budgets{UnboundedLookahead: true},
		})
		if err == nil || !strings.Contains(err.Error(), "unboundedLookahead applies only to choicePolicy first") {
			t.Fatalf("err = %v, want incompatible longest + unboundedLookahead error", err)
		}
	})

	t.Run("rule-bounded-lookahead-overrides-global-unbounded", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\ntoken a = \"a\"\ntoken b = \"b\"\nroot doc = a | b\n")
		mod, err := codegenir.Lower(prog, codegenir.Options{
			ChoicePolicy: codegenir.ChoiceFirst,
			Budgets:      codegenir.Budgets{UnboundedLookahead: true},
			RulePolicies: map[fragments.Identity]codegenir.RulePolicy{
				prog.Selected.ID: {Lookahead: 2},
			},
		})
		if err != nil {
			t.Fatalf("Lower: %v", err)
		}
		rule, ok := mod.RuleByID(mod.Entry.ID)
		if !ok {
			t.Fatal("missing entry rule")
		}
		if rule.ChoicePolicy != codegenir.ChoiceFirst || rule.Lookahead != 2 || rule.UnboundedLookahead {
			t.Fatalf("rule = {Policy:%q Lookahead:%d Unbounded:%v}, want {first 2 false}", rule.ChoicePolicy, rule.Lookahead, rule.UnboundedLookahead)
		}
		if rule.Body == nil || rule.Body.Choice == nil {
			t.Fatalf("rule.Body = %+v, want ExprChoice with ChoiceSpec", rule.Body)
		}
		if rule.Body.Choice.Policy != codegenir.ChoiceFirst || rule.Body.Choice.Lookahead != 2 || rule.Body.Choice.UnboundedLookahead {
			t.Fatalf("Expr.Choice = %+v, want {first 2 false}", rule.Body.Choice)
		}
	})

	t.Run("exact-repeat-overflow-refused", func(t *testing.T) {
		prog := loadProgram(t, "language Demo\nroot Entry = \"a\"{999999999999999999999999999999999999}\n")
		_, err := codegenir.Lower(prog, codegenir.Options{})
		var diag *fragments.Diagnostic
		if !errors.As(err, &diag) || !strings.Contains(diag.Message, "exact repeat count") {
			t.Fatalf("err = %v, want Diagnostic about exact repeat count overflow", err)
		}
		if diag.Line != 2 {
			t.Fatalf("diag.Line = %d, want 2", diag.Line)
		}
	})
}

func TestLowerTokenPredicatesInLookahead(t *testing.T) {
	src := `language Demo
token id = [a-z]+
root doc = &(id | "x") !(id) id
`
	prog := loadProgram(t, src)
	mod, err := codegenir.Lower(prog, codegenir.Options{})
	if err != nil {
		t.Fatalf("Lower: %v", err)
	}
	rule, ok := mod.RuleByID(mod.Entry.ID)
	if !ok || rule.Body == nil || rule.Body.Kind != codegenir.ExprSequence || len(rule.Body.Children) != 3 {
		t.Fatalf("unexpected doc rule body: %+v", rule)
	}
	pos := rule.Body.Children[0]
	if pos.Kind != codegenir.ExprLookaheadPos || len(pos.Predicates) != 2 {
		t.Fatalf("pos = %+v, want ExprLookaheadPos with 2 predicates", pos)
	}
	if pos.Predicates[0].Kind != codegenir.PredicateTokenRef || pos.Predicates[0].Ref.FlatName != "id" {
		t.Fatalf("pred[0] = %+v, want token ref id", pos.Predicates[0])
	}
	if pos.Predicates[1].Kind != codegenir.PredicateLiteral || pos.Predicates[1].Literal != "x" {
		t.Fatalf("pred[1] = %+v, want literal x", pos.Predicates[1])
	}
	neg := rule.Body.Children[1]
	if neg.Kind != codegenir.ExprLookaheadNeg || len(neg.Predicates) != 1 {
		t.Fatalf("neg = %+v, want ExprLookaheadNeg with 1 predicate", neg)
	}
}

func TestLowerRecursiveRootListLiteralOrder(t *testing.T) {
	src := "language Demo\nroot Items = Items \",\" \"x\" | \"x\"\n"
	prog := loadProgram(t, src)

	direct, err := codegenir.Lower(prog, codegenir.Options{})
	if err != nil {
		t.Fatalf("direct Lower: %v", err)
	}
	want := []string{"x", ","}
	if len(direct.Literals) != len(want) || direct.Literals[0] != want[0] || direct.Literals[1] != want[1] {
		t.Fatalf("direct Literals = %v, want %v", direct.Literals, want)
	}

	preLowered, _, err := codegenir.LowerRecursiveLists(prog, codegenir.ModeStandalone)
	if err != nil {
		t.Fatalf("LowerRecursiveLists: %v", err)
	}
	fromPreLowered, err := codegenir.Lower(preLowered, codegenir.Options{})
	if err != nil {
		t.Fatalf("pre-lowered Lower: %v", err)
	}
	if len(fromPreLowered.Literals) != len(want) || fromPreLowered.Literals[0] != want[0] || fromPreLowered.Literals[1] != want[1] {
		t.Fatalf("pre-lowered Literals = %v, want %v", fromPreLowered.Literals, want)
	}
}
