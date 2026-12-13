package yaccimport

import (
	"fmt"
	"sort"
	"strings"
)

// LoweredPrecRef records a direct operator-precedence production mechanically
// lowered into stratified EBNF + Prosa expr cores.
type LoweredPrecRef struct {
	Rule          string   `json:"rule"`
	Kind          string   `json:"kind"` // "simple-expr", "restricted-expr", or "full-shift-prec"
	ExprCores     []string `json:"exprCores"`
	QuantifiedOps int      `json:"quantifiedOps,omitempty"`
}

// ExprOpSpec represents one operator line inside a generated Prosa expr block.
type ExprOpSpec struct {
	Form     string     // "prefix", "infix", or "postfix"
	Assoc    string     // "left", "right", "nonassoc" (infix only)
	Power    int        // positive binding power
	Token    Symbol     // leading operator token/literal
	Kind     string     // AST node kind identifier after "as"
	TailAlts [][]Symbol // optional postfix tail alternatives (empty for unary/no-tail postfix)
}

// ExprSpec describes a generated Prosa expr declaration (emitted as `expr Name = { ... }`).
type ExprSpec struct {
	Name string
	Atom string // Prosa rule name for `atom <Atom>;`
	Ops  []ExprOpSpec
}

type opArmKind int

const (
	armAtom opArmKind = iota
	armPrefix
	armPostfix
	armInfix
	armTernaryOrMulti // e.g. BETWEEN b_expr AND P, LIKE P ESCAPE P
	armSubqPostfix    // e.g. P subquery_Op sub_type (select_with_parens | '(' P ')')
)

type classifiedArm struct {
	kind     opArmKind
	alt      Alternative
	level    int
	assoc    PrecAssoc
	opSyms   []Symbol // prefix op, postfix tail, infix mid, or subq op rule
	midExtra []Symbol // extra middle symbols (e.g. sub_type + rhs for subq, or b_expr + AND for BETWEEN)
	// For multi-P arms like LIKE P ESCAPE P: segments between P occurrences.
	sepSegments [][]Symbol
}

// lowerOperatorPrecedenceRules detects direct non-list operator-precedence
// productions (such as PostgreSQL a_expr and b_expr, or synthetic Bison
// expression grammars) and lowers each independently into stratified EBNF
// + Prosa expr cores on a cloned grammar.
func lowerOperatorPrecedenceRules(g *Grammar, roots []string, listRules map[string]bool) (*Grammar, map[string]ExprSpec, []LoweredPrecRef) {
	reachable, inClosure := computeClosure(g, roots)
	nullable := computeNullable(reachable, inClosure)
	firstPrec := computeOriginalFirstPrecKeys(reachable, inClosure, nullable)
	followPrec := computeOriginalFollowPrecKeys(reachable, inClosure, nullable, firstPrec)
	preciseRightCont := computePreciseRightContinuations(reachable, inClosure, nullable, firstPrec)
	pl := buildPrecLookup(g)
	cloned := cloneGrammar(g)
	exprSpecs := map[string]ExprSpec{}
	var lowered []LoweredPrecRef

	// Process reachable productions in deterministic order.
	for _, origP := range reachable {
		if listRules[origP.Name] {
			continue
		}
		p := cloned.ByName[origP.Name]
		if p == nil || !hasDirectLeftRec(p) {
			continue
		}
		arms, ok := classifyPrecedenceProduction(cloned, pl, p, inClosure, nullable, firstPrec, followPrec, preciseRightCont)
		if !ok {
			continue
		}
		ref, specs, ok := emitPrecedenceLowering(cloned, pl, p, arms)
		if !ok {
			continue
		}
		for k, v := range specs {
			exprSpecs[k] = v
		}
		lowered = append(lowered, ref)
	}

	sort.Slice(lowered, func(i, j int) bool {
		return lowered[i].Rule < lowered[j].Rule
	})
	return cloned, exprSpecs, lowered
}

func hasDirectLeftRec(p *Production) bool {
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == p.Name {
			return true
		}
	}
	return false
}

// isDelimitedTail checks if tail ends with a closed delimiter (like ')' or a
// rule whose alternatives are all parenthesized like select_with_parens).
func isClosedSubqueryRule(g *Grammar, sym Symbol) bool {
	if sym.IsLiteral {
		return false
	}
	p := g.ByName[sym.Name]
	if p == nil || len(p.Alternatives) == 0 {
		return false
	}
	// Check if every alternative starts with a token/literal (or delegates to single-symbol rules
	// that expand to token/literal sequences) — e.g. subquery_Op -> all_Op | OPERATOR '(' any_operator ')' | LIKE | NOT_LA LIKE ...
	// and crucially spans multiple precedence levels!
	pl := buildPrecLookup(g)
	levels := map[int]bool{}
	seqs := expandSymbolUnion(g, sym, map[string]bool{})
	if len(seqs) < 2 {
		return false
	}
	for _, seq := range seqs {
		if len(seq) == 0 {
			return false
		}
		if lvl, _, ok := pl.tokenPrec(seq[0]); ok {
			levels[lvl] = true
		}
	}
	return len(levels) >= 2
}

// expandSymbolUnion expands a nonterminal whose alternatives are operator
// spellings (transitively through single-symbol nonterminal references like
// subquery_Op -> all_Op -> MathOp).
func expandSymbolUnion(g *Grammar, sym Symbol, visited map[string]bool) [][]Symbol {
	if sym.IsLiteral {
		return [][]Symbol{{sym}}
	}
	p := g.ByName[sym.Name]
	if p == nil || visited[sym.Name] {
		return [][]Symbol{{sym}}
	}
	visited[sym.Name] = true
	defer delete(visited, sym.Name)

	var out [][]Symbol
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) == 0 {
			continue
		}
		if len(alt.Symbols) == 1 && !alt.Symbols[0].IsLiteral && g.ByName[alt.Symbols[0].Name] != nil {
			out = append(out, expandSymbolUnion(g, alt.Symbols[0], visited)...)
			continue
		}
		out = append(out, append([]Symbol(nil), alt.Symbols...))
	}
	return out
}

// bisonRulePrec computes GNU Bison's reduction precedence for alt: explicit
// %prec when present, otherwise the precedence of the last terminal symbol in
// alt.Symbols (returning false if that last terminal has no declared
// precedence, matching Bison rather than skipping to earlier terminals).
func bisonRulePrec(g *Grammar, pl precLookup, alt Alternative) (int, PrecAssoc, bool) {
	if alt.Prec != "" {
		return pl.precSym(alt.Prec)
	}
	for i := len(alt.Symbols) - 1; i >= 0; i-- {
		s := alt.Symbols[i]
		if !isSingleTokenSymbol(g, s) {
			continue
		}
		return pl.tokenPrec(s)
	}
	return 0, "", false
}

func classifyPrecedenceProduction(
	g *Grammar,
	pl precLookup,
	p *Production,
	inClosure, nullable map[string]bool,
	firstPrec, followPrec, preciseRightCont map[string]map[string]bool,
) ([]classifiedArm, bool) {
	var arms []classifiedArm
	hasAtom := false
	hasOp := false

	// Collect all operator shift tokens of P (leading shift tokens after P on
	// every left-recursive arm of P) for split shift-vs-reduction postfix checks.
	pShiftToks := map[string]bool{}
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) >= 2 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == p.Name {
			f, _ := firstPrecKeysOfSeq(alt.Symbols[1:], inClosure, nullable, firstPrec)
			for tk := range f {
				pShiftToks[tk] = true
			}
		}
	}

	for _, alt := range p.Alternatives {
		syms := alt.Symbols
		if len(syms) == 0 {
			return nil, false
		}
		startsWithP := !syms[0].IsLiteral && syms[0].Name == p.Name
		endsWithP := !syms[len(syms)-1].IsLiteral && syms[len(syms)-1].Name == p.Name

		// Count top-level occurrences of P outside parentheses.
		pPos := []int{}
		depth := 0
		for i, s := range syms {
			if s.IsLiteral && s.Name == "(" {
				depth++
			} else if s.IsLiteral && s.Name == ")" && depth > 0 {
				depth--
			}
			if depth == 0 && !s.IsLiteral && s.Name == p.Name {
				pPos = append(pPos, i)
			}
		}

		// Atom: no top-level leading or trailing P (may contain parenthesized P, e.g. '(' P ')').
		if !startsWithP && !endsWithP && len(pPos) == 0 {
			hasAtom = true
			arms = append(arms, classifiedArm{kind: armAtom, alt: alt})
			continue
		}

		lvl, assoc, ok := 0, PrecAssoc(""), false
		if !startsWithP && endsWithP && len(pPos) == 1 && pPos[0] == len(syms)-1 {
			// Prefix arm: no leading P, so Bison reduction precedence alone governs.
			lvl, assoc, ok = bisonRulePrec(g, pl, alt)
		} else if startsWithP && !endsWithP && len(pPos) == 1 && pPos[0] == 0 {
			// Postfix arm (closed on right): shift precedence is determined by the
			// leading operator symbol's shift token(s), except for multi-tier
			// quantified subquery rules (subquery_Op) which are partitioned by
			// shift token tier in lowerFullShiftPrecExpr.
			if len(syms) >= 2 && isSingleTokenSymbol(g, syms[1]) {
				shiftLvl, shiftAssoc, shiftOK := pl.tokenPrec(syms[1])
				if !shiftOK {
					return nil, false
				}
				ruleLvl, ruleAssoc, ruleOK := bisonRulePrec(g, pl, alt)
				if alt.Prec != "" && !ruleOK {
					return nil, false
				}
				if ruleOK && (ruleLvl != shiftLvl || ruleAssoc != shiftAssoc) {
					if !canAdmitSplitPrecPostfix(p, alt, syms[1:], pl, inClosure, nullable, preciseRightCont, pShiftToks, followPrec[p.Name], ruleLvl, ruleAssoc) {
						return nil, false
					}
				}
				lvl, assoc, ok = shiftLvl, shiftAssoc, true
			} else if len(syms) >= 3 && isClosedSubqueryRule(g, syms[1]) {
				lvl, assoc, ok = bisonRulePrec(g, pl, alt)
			} else if len(syms) >= 2 {
				lvl, assoc, ok = bisonRulePrec(g, pl, alt)
				if ok && !shiftTokensMatchRulePrec(g, pl, syms[1], lvl, assoc) {
					return nil, false
				}
			}
		} else if startsWithP && endsWithP && len(pPos) >= 2 && pPos[0] == 0 && pPos[len(pPos)-1] == len(syms)-1 {
			// Open infix/multi-operand arm: Bison uses rule precedence (explicit
			// %prec or last terminal) for reduction and the leading operator
			// symbol's shift token(s) for shifting. Reject split shift-vs-reduction
			// precedence (including through nonterminal wrappers) so we never
			// silently misgroup under a single precedence tier.
			ruleLvl, ruleAssoc, ruleOK := bisonRulePrec(g, pl, alt)
			if !ruleOK {
				return nil, false
			}
			if len(syms) < 2 || !shiftTokensMatchRulePrec(g, pl, syms[1], ruleLvl, ruleAssoc) {
				return nil, false
			}
			lvl, assoc, ok = ruleLvl, ruleAssoc, true
		} else {
			return nil, false
		}
		if !ok {
			return nil, false
		}

		if !startsWithP && endsWithP && len(pPos) == 1 && pPos[0] == len(syms)-1 {
			hasOp = true
			arms = append(arms, classifiedArm{
				kind:   armPrefix,
				alt:    alt,
				level:  lvl,
				assoc:  assoc,
				opSyms: syms[:len(syms)-1],
			})
			continue
		}

		if startsWithP && !endsWithP && len(pPos) == 1 && pPos[0] == 0 {
			hasOp = true
			tail := syms[1:]
			// Detect multi-tier quantified postfix arm (e.g. a_expr subquery_Op sub_type ...).
			if len(tail) >= 2 && isClosedSubqueryRule(g, tail[0]) {
				arms = append(arms, classifiedArm{
					kind:     armSubqPostfix,
					alt:      alt,
					level:    lvl,
					assoc:    assoc,
					opSyms:   []Symbol{tail[0]},
					midExtra: tail[1:],
				})
			} else {
				arms = append(arms, classifiedArm{
					kind:   armPostfix,
					alt:    alt,
					level:  lvl,
					assoc:  assoc,
					opSyms: tail,
				})
			}
			continue
		}

		if startsWithP && endsWithP && len(pPos) == 2 && pPos[0] == 0 && pPos[1] == len(syms)-1 {
			hasOp = true
			arms = append(arms, classifiedArm{
				kind:   armInfix,
				alt:    alt,
				level:  lvl,
				assoc:  assoc,
				opSyms: syms[1 : len(syms)-1],
			})
			continue
		}

		if startsWithP && endsWithP && len(pPos) >= 3 && pPos[0] == 0 && pPos[len(pPos)-1] == len(syms)-1 {
			// Multi-operand infix/ternary like `a_expr LIKE a_expr ESCAPE a_expr`.
			hasOp = true
			var segs [][]Symbol
			for k := 0; k < len(pPos)-1; k++ {
				segs = append(segs, syms[pPos[k]+1:pPos[k+1]])
			}
			arms = append(arms, classifiedArm{
				kind:        armTernaryOrMulti,
				alt:         alt,
				level:       lvl,
				assoc:       assoc,
				opSyms:      segs[0],
				sepSegments: segs,
			})
			continue
		}

		return nil, false
	}

	if !hasAtom || !hasOp {
		return nil, false
	}
	return arms, true
}

func isSingleTokenSymbol(g *Grammar, s Symbol) bool {
	if s.IsLiteral {
		return true
	}
	return g.ByName[s.Name] == nil
}

// canAdmitSplitPrecPostfix reports whether a closed postfix arm `P opTail %prec R`
// whose rule precedence differs from its leading shift token's precedence can be
// safely bound at its shift precedence level.
//
// This is sound when R never governs a shift/reduce decision at the right end
// of `P opTail`:
//  1. `P opTail` is not a strict prefix of any other alternative of P.
//  2. The trailing symbol of `opTail` is not nullable, its precise left-corner
//     continuation tokens do not intersect P's operator shift tokens (`pShiftToks`),
//     and for any precise continuation token in `FOLLOW(P)` Bison would shift it
//     over the arm's rule precedence `(ruleLvl, ruleAssoc)`.
func canAdmitSplitPrecPostfix(
	p *Production,
	alt Alternative,
	opTail []Symbol,
	pl precLookup,
	inClosure, nullable map[string]bool,
	preciseRightCont map[string]map[string]bool,
	pShiftToks map[string]bool,
	followP map[string]bool,
	ruleLvl int,
	ruleAssoc PrecAssoc,
) bool {
	if len(opTail) == 0 {
		return false
	}
	// (1) Reject if `P opTail` is a strict prefix of another arm of P.
	for _, other := range p.Alternatives {
		if len(other.Symbols) > len(alt.Symbols) && symbolsHasPrefix(alt.Symbols, other.Symbols) {
			return false
		}
	}
	// (2) Reject if the trailing symbol of opTail is nullable or has a precise
	// left-corner continuation that conflicts with P's own shift tokens or with
	// FOLLOW(P) under the arm's rule precedence.
	last := opTail[len(opTail)-1]
	if !last.IsLiteral && inClosure[last.Name] && nullable[last.Name] {
		return false
	}
	cont := preciseRightContOfSeq(opTail, inClosure, nullable, preciseRightCont)
	for tk := range cont {
		if pShiftToks[tk] {
			return false
		}
		if followP[tk] && !bisonShiftsOverRulePrec(pl, ruleLvl, ruleAssoc, tk) {
			return false
		}
	}
	return true
}

// emitPrecedenceLowering dispatches to simple-expr, restricted-expr (b_expr),
// or full shift-precedence lowering (a_expr) based strictly on the classified
// alternatives of p.
func emitPrecedenceLowering(g *Grammar, pl precLookup, p *Production, arms []classifiedArm) (LoweredPrecRef, map[string]ExprSpec, bool) {
	// Determine structural complexity of p:
	// - hasSubq: has multi-tier quantified postfix arm (subquery_Op)
	// - hasLowPrefixNot: has a %right prefix tier strictly below a %nonassoc tier (NOT / NOT_LA)
	// - hasPostIS: has postfix arms at a %nonassoc tier that also has binary arms or lies below arithmetic
	hasSubq := false
	hasNonAssoc := false
	hasMultiTokenOp := false
	hasTernary := false

	// Collect all distinct precedence levels (sorted ascending: loosest -> tightest).
	lvlSet := map[int]bool{}
	lvlAssoc := map[int]PrecAssoc{}
	for _, arm := range arms {
		if arm.kind == armAtom {
			continue
		}
		lvlSet[arm.level] = true
		lvlAssoc[arm.level] = arm.assoc
		if arm.kind == armSubqPostfix {
			hasSubq = true
		}
		if arm.kind == armTernaryOrMulti {
			hasTernary = true
		}
		if arm.assoc == PrecNonAssoc {
			hasNonAssoc = true
		}
		if (arm.kind == armInfix || arm.kind == armPrefix) && (len(arm.opSyms) != 1 || !isSingleTokenSymbol(g, arm.opSyms[0])) {
			hasMultiTokenOp = true
		}
		if arm.kind == armPostfix && (len(arm.opSyms) == 0 || !isSingleTokenSymbol(g, arm.opSyms[0])) {
			hasMultiTokenOp = true
		}
	}

	var levels []int
	for l := range lvlSet {
		levels = append(levels, l)
	}
	sort.Ints(levels)

	// Detect low-precedence prefix NOT tier: a %right prefix-only tier below at least one %nonassoc tier.
	lowestNonAssocLvl := 0
	for _, l := range levels {
		if lvlAssoc[l] == PrecNonAssoc {
			lowestNonAssocLvl = l
			break
		}
	}
	notPrefixLvl := 0
	if lowestNonAssocLvl > 0 {
		for _, l := range levels {
			if l >= lowestNonAssocLvl {
				break
			}
			if lvlAssoc[l] == PrecRight && tierOnlyPrefix(arms, l) {
				notPrefixLvl = l
			}
		}
	}

	// Case 1: Simple pure p.Expr grammar (no multi-token ops, no subq, no ternary,
	// no postfix at %nonassoc, no low-precedence NOT prefix).
	hasPostfixAtNonAssoc := false
	for _, arm := range arms {
		if arm.kind == armPostfix && arm.assoc == PrecNonAssoc {
			hasPostfixAtNonAssoc = true
		}
	}
	if !hasSubq && !hasMultiTokenOp && !hasTernary && !hasPostfixAtNonAssoc && notPrefixLvl == 0 {
		return lowerSimpleExpr(g, p, arms)
	}

	// Case 2: Restricted b_expr-like grammar (no NOT prefix tier, no subq, no ternary,
	// may have low-precedence generic prefix qual_Op, multi-token %left Op, %nonassoc cmp,
	// and %nonassoc IS postfix + binary).
	if notPrefixLvl == 0 && !hasSubq && !hasTernary {
		return lowerRestrictedExpr(g, p, arms, levels, lvlAssoc, hasNonAssoc)
	}

	// Case 3: Full shift-precedence lowering (PostgreSQL a_expr and synthetic equivalents).
	return lowerFullShiftPrecExpr(g, pl, p, arms, levels, lvlAssoc, notPrefixLvl)
}

func tierOnlyPrefix(arms []classifiedArm, lvl int) bool {
	found := false
	for _, a := range arms {
		if a.kind == armAtom || a.level != lvl {
			continue
		}
		if a.kind != armPrefix {
			return false
		}
		found = true
	}
	return found
}

func opKindName(ruleName, role string, idx int) string {
	base := sanitizeBase(ruleName)
	return fmt.Sprintf("%s_%s_%d", base, role, idx)
}

// prefixPower computes the Prosa `expr` binding power for a single-token prefix
// arm. LeafKit's Pratt engine admits same-power (leftBP >= P) infix/postfix
// operators inside a prefix operand, which matches Bison %right; for %left,
// Bison reduces the prefix before shifting an equal-precedence infix/postfix
// operator, modeled by level*10 + 1 (strictly above same-tier level*10 and
// strictly below tighter (level+1)*10).
func prefixPower(arm classifiedArm) int {
	if arm.assoc == PrecLeft {
		return arm.level*10 + 1
	}
	return arm.level * 10
}

// lowerSimpleExpr lowers a pure single-token operator-precedence rule into one

// formatExprSpec renders a Prosa `expr` declaration using nameMap for symbols.
func formatExprSpec(spec ExprSpec, nameMap map[string]string) (string, error) {
	var b strings.Builder
	exprName := spec.Name
	if mapped, ok := nameMap[exprName]; ok {
		exprName = mapped
	}
	atomName := spec.Atom
	if mapped, ok := nameMap[atomName]; ok {
		atomName = mapped
	}
	fmt.Fprintf(&b, "expr %s = {\n", exprName)
	fmt.Fprintf(&b, "  atom %s;\n", atomName)
	for _, op := range spec.Ops {
		tokStr, err := formatExprSymbol(op.Token, nameMap)
		if err != nil {
			return "", err
		}
		switch op.Form {
		case "prefix":
			fmt.Fprintf(&b, "  prefix %d %s as %s;\n", op.Power, tokStr, op.Kind)
		case "infix":
			fmt.Fprintf(&b, "  infix %s %d %s as %s;\n", op.Assoc, op.Power, tokStr, op.Kind)
		case "postfix":
			if len(op.TailAlts) == 0 {
				fmt.Fprintf(&b, "  postfix %d %s as %s;\n", op.Power, tokStr, op.Kind)
			} else {
				tailParts := make([]string, 0, len(op.TailAlts))
				for _, alt := range op.TailAlts {
					parts := make([]string, 0, len(alt))
					for _, s := range alt {
						fs, err := formatExprSymbol(s, nameMap)
						if err != nil {
							return "", err
						}
						parts = append(parts, fs)
					}
					tailParts = append(tailParts, strings.Join(parts, " "))
				}
				tailExpr := strings.Join(tailParts, " | ")
				if len(tailParts) > 1 {
					tailExpr = "(" + tailExpr + ")"
				}
				fmt.Fprintf(&b, "  postfix %d %s as %s tail %s;\n", op.Power, tokStr, op.Kind, tailExpr)
			}
		}
	}
	b.WriteString("}\n")
	return b.String(), nil
}

func formatExprSymbol(s Symbol, nameMap map[string]string) (string, error) {
	if s.IsLiteral {
		return formatProsaString(s.Name)
	}
	if mapped, ok := nameMap[s.Name]; ok {
		return mapped, nil
	}
	return s.Name, nil
}
