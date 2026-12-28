package gogen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	f "github.com/xiam/prosa/fragments"
)

// Check runs the same validation as Generate and reports any proven choice
// shadowing in the declarations that would be emitted.
func Check(p *f.Program, options Options) ([]string, error) {
	var warnings []string
	_, err := generate(p, options, func(g *generator) {
		warnings = g.shadowWarnings()
	})
	return warnings, err
}

// A choice operand matches either a token kind or exact token text.
type shadowOperand struct {
	kind string
	text string
}

type shadowArm struct {
	operands []shadowOperand
	terms    []*f.Expr
	captured bool
}

// A witness records the properties known at each token position. In a host
// grammar only the property required by the later arm is known.
type shadowWitness struct {
	tokens []shadowOperand
	label  string
}

const maxShadowTokens = 64

func (g *generator) shadowWarnings() []string {
	if g.options.LexicalOnly {
		return nil
	}
	sources := make(map[string]string, len(g.p.Files))
	for _, file := range g.p.Files {
		sources[file.Path] = file.Source
	}
	var warnings []string
	var lexer *witnessLexer
	for _, d := range g.declarations {
		if d.Kind != "node" && d.Kind != "anyof" && d.Kind != "root" {
			continue
		}
		binding := g.rules[d.ID]
		policy := binding.ChoicePolicy
		if policy == "" {
			policy = g.options.ChoicePolicy
		}
		if policy == "longest" || binding.UnboundedLookahead || binding.Guard != "" {
			continue
		}
		budget := max(1, binding.Lookahead)
		checkChoice := func(e *f.Expr) {
			arms := make([]shadowArm, len(e.Children))
			for i, arm := range e.Children {
				if !g.collectShadowArm(arm, &arms[i]) || len(arms[i].operands) == 0 {
					return
				}
			}

			for later := 1; later < len(arms); later++ {
				if !hasShadowPrefix(arms[:later], arms[later].operands, budget) {
					continue
				}
				var witness shadowWitness
				if g.options.Bindings == nil {
					if lexer == nil {
						lexer = newWitnessLexer(g)
					}
					witness = lexer.witness(arms[later].operands)
				} else {
					witness = hostWitness(arms[later].operands)
				}
				earlier := blockingArm(arms[:later], arms[later].operands, witness.tokens, budget)
				if earlier < 0 {
					continue
				}
				source := sources[d.File]
				blocked := shadowLocation(d.File, source, e.Children[later].Span.Start)
				blocker := shadowLocation(d.File, source, e.Children[earlier].Span.Start)
				unit := "tokens"
				if budget == 1 {
					unit = "token"
				}
				message := fmt.Sprintf("%s: warning: alternative %d of %s is shadowed by alternative %d at %s with first lookahead of %d %s. Witness: %s.",
					blocked, later+1, d.Name, earlier+1, blocker, budget, unit, witness.label)
				if rewrite := shadowRewrite(source, arms, witness.tokens, budget); rewrite != "" {
					message += " Factor the common prefix: " + rewrite
				} else {
					message += " Consider factoring the common prefix and review captures."
				}
				warnings = append(warnings, message)
			}
		}
		if d.Kind == "anyof" {
			for _, alt := range anyofAlternatives(d.Expression) {
				walkShadowChoices(alt, checkChoice)
			}
		} else {
			walkShadowChoices(d.Expression, checkChoice)
		}
	}
	return warnings
}

// The generated rule omits the operand of an exact zero repetition.
func walkShadowChoices(e *f.Expr, visit func(*f.Expr)) {
	if e.Kind == f.Exact {
		count, _ := strconv.Atoi(e.Count)
		if count == 0 {
			return
		}
	}
	if e.Kind == f.Choice && len(e.Children) > 1 {
		visit(e)
	}
	for _, child := range e.Children {
		walkShadowChoices(child, visit)
	}
}

func (g *generator) collectShadowArm(e *f.Expr, arm *shadowArm) bool {
	var operand shadowOperand
	switch e.Kind {
	case f.Sequence, f.Group, f.Capture:
		arm.captured = arm.captured || e.Kind == f.Capture
		for _, child := range e.Children {
			if !g.collectShadowArm(child, arm) {
				return false
			}
		}
		return true
	case f.Literal:
		if g.options.Bindings != nil && g.options.Bindings.Literals[e.Text] != "" {
			return false
		}
		operand.text = e.Text
	case f.ReferenceExpr:
		ref := e.Reference
		if ref.External || ref.Kind != "token" {
			return false
		}
		d, _ := g.lookup(ref.Identity)
		operand.kind = d.FlatName
	default:
		return false
	}
	if len(arm.operands) == maxShadowTokens {
		return false
	}
	arm.operands = append(arm.operands, operand)
	arm.terms = append(arm.terms, e)
	return true
}

func hasShadowPrefix(earlier []shadowArm, later []shadowOperand, budget int) bool {
	if len(later) < budget {
		return false
	}
	for _, arm := range earlier {
		if len(arm.operands) >= budget && slices.Equal(arm.operands[:budget], later[:budget]) {
			return true
		}
	}
	return false
}

// A previous arm that succeeds preempts the witness and an unknown match
// prevents a proof. Report the first arm that commits and then fails only if
// its shared prefix covers the budget for every match of the later arm.
func blockingArm(earlier []shadowArm, later, tokens []shadowOperand, budget int) int {
	if len(tokens) == 0 {
		return -1
	}
	for i, arm := range earlier {
		matched, certain := matchingPrefix(arm.operands, tokens)
		if !certain {
			return -1
		}
		if matched == len(arm.operands) {
			return -1
		}
		if matched >= budget {
			if slices.Equal(arm.operands[:budget], later[:budget]) {
				return i
			}
			return -1
		}
	}
	return -1
}

func matchingPrefix(operands, tokens []shadowOperand) (int, bool) {
	for i, operand := range operands[:min(len(operands), len(tokens))] {
		token := tokens[i]
		if operand.kind != "" {
			if token.kind == "" {
				return i, false
			}
			if token.kind != operand.kind {
				return i, true
			}
		} else {
			if token.text == "" {
				return i, false
			}
			if token.text != operand.text {
				return i, true
			}
		}
	}
	return min(len(operands), len(tokens)), true
}

func hostWitness(operands []shadowOperand) shadowWitness {
	labels := make([]string, 0, len(operands))
	for _, operand := range operands {
		if operand.kind != "" {
			labels = append(labels, operand.kind)
		} else {
			labels = append(labels, strconv.Quote(operand.text))
		}
	}
	return shadowWitness{tokens: operands, label: "tokens [" + strings.Join(labels, " ") + "]"}
}

func shadowRewrite(source string, arms []shadowArm, tokens []shadowOperand, budget int) string {
	if len(arms) != 2 || arms[0].captured || arms[1].captured {
		return ""
	}
	a, b := arms[0], arms[1]
	prefix := budget
	for prefix < min(len(a.operands), len(b.operands)) && a.operands[prefix] == b.operands[prefix] {
		prefix++
	}
	if len(a.terms) <= prefix || len(b.terms) <= prefix {
		return ""
	}
	matched, certain := matchingPrefix(a.operands[prefix:], tokens[prefix:])
	if !certain || matched >= budget {
		return ""
	}
	terms := func(terms []*f.Expr) string {
		text := make([]string, 0, len(terms))
		for _, term := range terms {
			text = append(text, source[term.Span.Start:term.Span.End])
		}
		return strings.Join(text, " ")
	}
	return terms(a.terms[:prefix]) + " (" + terms(a.terms[prefix:]) + " | " + terms(b.terms[prefix:]) + ")"
}

func shadowLocation(file, source string, offset int) string {
	line, start := 1, 0
	for i := 0; i < offset; i++ {
		if source[i] == '\r' || source[i] == '\n' {
			if source[i] == '\r' && i+1 < offset && source[i+1] == '\n' {
				i++
			}
			line++
			start = i + 1
		}
	}
	return fmt.Sprintf("%s:%d:%d", file, line, utf8.RuneCountInString(source[start:offset])+1)
}
