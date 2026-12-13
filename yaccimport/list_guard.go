package yaccimport

// pureListGuardContext precomputes original-grammar (pre-lowering) precedence,
// FIRST/FOLLOW, right-edge continuation, and LR(1) closure data so pure-list
// left-recursion desugaring only fires when Bison's shift/reduce semantics
// provably match left-associative iteration `Base (tail_1 | ... | tail_k)*`.
type pureListGuardContext struct {
	g                *Grammar
	pl               precLookup
	reachable        []*Production
	inClosure        map[string]bool
	nullable         map[string]bool
	first            map[string]map[string]bool // ruleName -> set of symPrecKey(tok)
	follow           map[string]map[string]bool // ruleName -> set of symPrecKey(tok)
	preciseRightCont map[string]map[string]bool // ruleName -> left-corner-cycle continuation tokens at goto(I, ruleName)
}

func newPureListGuardContext(g *Grammar, roots []string) *pureListGuardContext {
	reach, inClosure := computeClosure(g, roots)
	nullable := computeNullable(reach, inClosure)
	pl := buildPrecLookup(g)
	first := computeOriginalFirstPrecKeys(reach, inClosure, nullable)
	follow := computeOriginalFollowPrecKeys(reach, inClosure, nullable, first)
	preciseRightCont := computePreciseRightContinuations(reach, inClosure, nullable, first)
	return &pureListGuardContext{
		g:                g,
		pl:               pl,
		reachable:        reach,
		inClosure:        inClosure,
		nullable:         nullable,
		first:            first,
		follow:           follow,
		preciseRightCont: preciseRightCont,
	}
}

func computeOriginalFirstPrecKeys(reachable []*Production, inClosure, nullable map[string]bool) map[string]map[string]bool {
	first := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		first[p.Name] = map[string]bool{}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			dst := first[p.Name]
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] {
						k := symPrecKey(sym)
						if !dst[k] {
							dst[k] = true
							changed = true
						}
						break
					}
					for k := range first[sym.Name] {
						if !dst[k] {
							dst[k] = true
							changed = true
						}
					}
					if !nullable[sym.Name] {
						break
					}
				}
			}
		}
	}
	return first
}

func firstPrecKeysOfSeq(syms []Symbol, inClosure, nullable map[string]bool, first map[string]map[string]bool) (map[string]bool, bool) {
	out := map[string]bool{}
	allNull := true
	for _, sym := range syms {
		if sym.IsLiteral || !inClosure[sym.Name] {
			out[symPrecKey(sym)] = true
			allNull = false
			break
		}
		for k := range first[sym.Name] {
			out[k] = true
		}
		if !nullable[sym.Name] {
			allNull = false
			break
		}
	}
	return out, allNull
}

func computeOriginalFollowPrecKeys(
	reachable []*Production,
	inClosure, nullable map[string]bool,
	first map[string]map[string]bool,
) map[string]map[string]bool {
	follow := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		follow[p.Name] = map[string]bool{}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			for _, alt := range p.Alternatives {
				for i, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] {
						continue
					}
					dst := follow[sym.Name]
					remFirst, remNull := firstPrecKeysOfSeq(alt.Symbols[i+1:], inClosure, nullable, first)
					for k := range remFirst {
						if !dst[k] {
							dst[k] = true
							changed = true
						}
					}
					if remNull {
						for k := range follow[p.Name] {
							if !dst[k] {
								dst[k] = true
								changed = true
							}
						}
					}
				}
			}
		}
	}
	return follow
}

// computePreciseRightContinuations computes, for every nonterminal S, the exact
// set of tokens that can be shifted in an LR state goto(I, S) alongside a
// completed reduction `[P -> ... S .]`:
//
// In LR(0)/LR(1), the shift items sitting in goto(I, S) after reducing S come
// exclusively from left-corner cycles containing S — rules `X -> alpha Y beta`
// (alpha nullable) where X and S lie in the same left-corner SCC
// (`leftReach[X][S] && leftReach[S][X]`) and Y left-corner-reaches X
// (covering both direct left recursion `e -> e PLUS e` and mutual left-corner
// cycles `S -> T 'x'; T -> S`). Right-edge inheritance through non-cyclic
// children is intentionally excluded because those inner items are already
// reduced before goto(I, S) is reached.
func computePreciseRightContinuations(
	reachable []*Production,
	inClosure, nullable map[string]bool,
	first map[string]map[string]bool,
) map[string]map[string]bool {
	// Precompute left-corner reachability: leftReach[A][B] iff A =>* B ...
	leftReach := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		leftReach[p.Name] = map[string]bool{p.Name: true}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			dst := leftReach[p.Name]
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] {
						break
					}
					for target := range leftReach[sym.Name] {
						if !dst[target] {
							dst[target] = true
							changed = true
						}
					}
					if !nullable[sym.Name] {
						break
					}
				}
			}
		}
	}

	// Collect direct/mutual left-corner continuation tokens per rule X.
	direct := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		dst := map[string]bool{}
		for _, alt := range p.Alternatives {
			syms := alt.Symbols
			for k := 0; k < len(syms)-1; k++ {
				s := syms[k]
				if !s.IsLiteral && inClosure[s.Name] && leftReach[s.Name][p.Name] {
					f, _ := firstPrecKeysOfSeq(syms[k+1:], inClosure, nullable, first)
					for tk := range f {
						dst[tk] = true
					}
				}
				if s.IsLiteral || !inClosure[s.Name] || !nullable[s.Name] {
					break
				}
			}
		}
		direct[p.Name] = dst
	}

	// Propagate within each left-corner SCC: if S and X are mutually left-corner
	// reachable (`leftReach[S][X] && leftReach[X][S]`), any shift continuation
	// of X is also reachable from goto(I, S).
	rc := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		dst := map[string]bool{}
		for _, q := range reachable {
			if leftReach[p.Name][q.Name] && leftReach[q.Name][p.Name] {
				for tk := range direct[q.Name] {
					dst[tk] = true
				}
			}
		}
		rc[p.Name] = dst
	}
	return rc
}

// preciseRightContOfSeq returns the precise left-corner continuation tokens for
// the trailing symbol(s) of syms (walking backward only across trailing
// nullable symbols). If syms ends with a terminal, returns empty.
func preciseRightContOfSeq(syms []Symbol, inClosure, nullable map[string]bool, preciseRC map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := len(syms) - 1; k >= 0; k-- {
		sym := syms[k]
		if sym.IsLiteral || !inClosure[sym.Name] {
			break
		}
		for tk := range preciseRC[sym.Name] {
			out[tk] = true
		}
		if !nullable[sym.Name] {
			break
		}
	}
	return out
}

// bisonShiftsOverRulePrec reports whether Bison resolves a shift/reduce
// conflict between a rule with precedence (ruleLvl, ruleAssoc) and a lookahead
// token key tokKey strictly in favor of SHIFT.
func bisonShiftsOverRulePrec(pl precLookup, ruleLvl int, ruleAssoc PrecAssoc, tokKey string) bool {
	tokLvl, ok := pl.level[tokKey]
	if !ok {
		return false
	}
	if ruleLvl < tokLvl {
		return true
	}
	return ruleLvl == tokLvl && ruleAssoc == PrecRight
}

func (ctx *pureListGuardContext) bisonShiftsOverRule(ruleLvl int, ruleAssoc PrecAssoc, tokKey string) bool {
	return bisonShiftsOverRulePrec(ctx.pl, ruleLvl, ruleAssoc, tokKey)
}

// canLowerPureList checks whether an original-grammar pure-list rule P satisfies
// both:
//  1. Unified arm-continuation guard: for every base or recursive arm of P whose
//     trailing symbol(s) can continue internally on a tail shift token t, Bison
//     resolves the conflict by shifting t (no rule precedence, or armLvl < tLvl,
//     or armLvl == tLvl && armAssoc == PrecRight).
//  2. Original-grammar LR(1)-closure caller/FOLLOW guard: for every reachable
//     caller alternative Q -> alpha P beta, every completed/empty rule reached
//     in the LR(1) closure from [Q -> alpha P . beta, FOLLOW(Q)] that carries a
//     rule precedence must let Bison shift every intersecting tail shift token t.
func (ctx *pureListGuardContext) canLowerPureList(ruleName string) bool {
	if ctx == nil {
		return true
	}
	origP := ctx.g.ByName[ruleName]
	if origP == nil || !ctx.inClosure[ruleName] {
		// Synthesized rule introduced by an earlier lowering pass.
		return true
	}

	// Collect recursive tail shift tokens on the original rule.
	hasPrecOnP := false
	for _, alt := range origP.Alternatives {
		if alt.Prec != "" {
			hasPrecOnP = true
		}
	}
	tailShiftKeys := map[string]bool{}
	for _, alt := range origP.Alternatives {
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == ruleName {
			if len(alt.Symbols) < 2 {
				return false
			}
			f, allNull := firstPrecKeysOfSeq(alt.Symbols[1:], ctx.inClosure, ctx.nullable, ctx.first)
			if hasPrecOnP && (len(f) == 0 || allNull) {
				return false
			}
			for tk := range f {
				tailShiftKeys[tk] = true
			}
		}
	}
	if len(tailShiftKeys) == 0 {
		return !hasPrecOnP
	}

	// For %prec-annotated lists, verify every tail shift token has a declared
	// precedence when any conflict comparison requires it, and verify no
	// unresolvable explicit %prec exists on P.
	if hasPrecOnP {
		for _, alt := range origP.Alternatives {
			if alt.Prec != "" {
				if _, _, ok := ctx.pl.precSym(alt.Prec); !ok {
					return false
				}
			}
		}
	}

	// Guard 1: Unified arm-continuation check across all base & recursive arms of P.
	// Check the trailing symbol's precise left-corner continuation against BOTH
	// P's own tailShiftKeys AND FOLLOW(P) so any arm whose rule precedence makes
	// Bison reduce before a FOLLOW token (like `p: A | p X e %prec HIGH` before
	// `PLUS` in `input: p PLUS e`) is refused rather than silently flattened.
	armLookaheads := make(map[string]bool, len(tailShiftKeys)+len(ctx.follow[ruleName]))
	for tk := range tailShiftKeys {
		armLookaheads[tk] = true
	}
	for tk := range ctx.follow[ruleName] {
		armLookaheads[tk] = true
	}
	for _, alt := range origP.Alternatives {
		armLvl, armAssoc, hasArmPrec := bisonRulePrec(ctx.g, ctx.pl, alt)
		if !hasArmPrec {
			continue
		}
		cont := preciseRightContOfSeq(alt.Symbols, ctx.inClosure, ctx.nullable, ctx.preciseRightCont)
		for tk := range armLookaheads {
			if !cont[tk] {
				continue
			}
			if !ctx.bisonShiftsOverRule(armLvl, armAssoc, tk) {
				return false
			}
		}
	}

	// Guard 1b: Prefix-shared recursive tails on P (e.g. `P 'a' %prec HIGH | P 'a' 'b'`).
	// At `P 'a' .` with lookahead `FIRST('b')`, if `P 'a'` has a rule precedence
	// that causes Bison to reduce instead of shifting into the longer tail,
	// flat longest-match iteration diverges from Bison.
	for i, alt := range origP.Alternatives {
		if len(alt.Symbols) < 2 || alt.Symbols[0].IsLiteral || alt.Symbols[0].Name != ruleName {
			continue
		}
		armLvl, armAssoc, hasArmPrec := bisonRulePrec(ctx.g, ctx.pl, alt)
		if !hasArmPrec {
			continue
		}
		for j, other := range origP.Alternatives {
			if i == j || len(other.Symbols) <= len(alt.Symbols) {
				continue
			}
			if other.Symbols[0].IsLiteral || other.Symbols[0].Name != ruleName {
				continue
			}
			if !symbolsHasPrefix(alt.Symbols, other.Symbols) {
				continue
			}
			nextToks, _ := firstPrecKeysOfSeq(other.Symbols[len(alt.Symbols):], ctx.inClosure, ctx.nullable, ctx.first)
			for tk := range nextToks {
				if !ctx.bisonShiftsOverRule(armLvl, armAssoc, tk) {
					return false
				}
			}
		}
	}

	// Guard 2: Original-grammar LR(1)-closure caller/FOLLOW & empty-reduction check.
	// Inspect every reachable caller alternative Q -> alpha P beta.
	for _, q := range ctx.reachable {
		qFollow := ctx.follow[q.Name]
		for _, qAlt := range q.Alternatives {
			for pos, sym := range qAlt.Symbols {
				if sym.IsLiteral || sym.Name != ruleName {
					continue
				}
				if q.Name == ruleName && pos == 0 {
					continue
				}
				beta := qAlt.Symbols[pos+1:]
				if !ctx.checkCallerLR1Closure(q, qAlt, beta, qFollow, tailShiftKeys) {
					return false
				}
			}
		}
	}

	return true
}

// checkCallerLR1Closure computes the LR(1) closure starting from
// [Q -> alpha P . beta, qFollow] and verifies that every completed/empty item
// reached in the closure (including Q -> alpha P . when beta is empty, every
// nested empty item X -> . reached via [A -> . X delta, L], and Q -> alpha P beta .
// when beta is entirely nullable) lets Bison shift every tail token in its
// lookahead.
func (ctx *pureListGuardContext) checkCallerLR1Closure(
	q *Production,
	qAlt Alternative,
	beta []Symbol,
	qFollow map[string]bool,
	tailShiftKeys map[string]bool,
) bool {
	checkRuleAgainstLA := func(alt Alternative, la map[string]bool) bool {
		rLvl, rAssoc, hasPrec := bisonRulePrec(ctx.g, ctx.pl, alt)
		if !hasPrec {
			return true
		}
		for tk := range tailShiftKeys {
			if !la[tk] {
				continue
			}
			if !ctx.bisonShiftsOverRule(rLvl, rAssoc, tk) {
				return false
			}
		}
		return true
	}

	// If beta is empty (or entirely nullable), check Q's alternative itself
	// against FOLLOW(Q).
	_, betaNull := firstPrecKeysOfSeq(beta, ctx.inClosure, ctx.nullable, ctx.first)
	if len(beta) == 0 || betaNull {
		if !checkRuleAgainstLA(qAlt, qFollow) {
			return false
		}
	}
	if len(beta) == 0 {
		return true
	}

	// Seed LR(1) closure over nonterminals at the left edge of beta (and across
	// any nullable prefix of beta).
	// laByRule[X] accumulates the lookahead set for items [X -> . rhs, L].
	laByRule := map[string]map[string]bool{}
	visitedRule := map[string]bool{}
	var queue []string
	inQueue := map[string]bool{}

	addLA := func(ruleName string, tokens map[string]bool) {
		if !ctx.inClosure[ruleName] {
			return
		}
		dst := laByRule[ruleName]
		if dst == nil {
			dst = map[string]bool{}
			laByRule[ruleName] = dst
		}
		added := !visitedRule[ruleName]
		visitedRule[ruleName] = true
		for tk := range tokens {
			if !dst[tk] {
				dst[tk] = true
				added = true
			}
		}
		if added && !inQueue[ruleName] {
			inQueue[ruleName] = true
			queue = append(queue, ruleName)
		}
	}

	// Seed from the nullable prefix of beta: for j = 0..len(beta)-1 while
	// beta[0..j-1] are nullable, [Q -> alpha P beta[0..j-1] . B_j beta[j+1..], qFollow]
	// gives B_j lookahead FIRST(beta[j+1..]) ∪ (qFollow if beta[j+1..] is nullable).
	for j := 0; j < len(beta); j++ {
		sym := beta[j]
		if sym.IsLiteral || !ctx.inClosure[sym.Name] {
			break
		}
		remFirst, remNull := firstPrecKeysOfSeq(beta[j+1:], ctx.inClosure, ctx.nullable, ctx.first)
		if remNull {
			for tk := range qFollow {
				remFirst[tk] = true
			}
		}
		addLA(sym.Name, remFirst)
		if !ctx.nullable[sym.Name] {
			break
		}
	}

	// Fixed-point LR(1) closure propagation:
	// For each queued rule A with lookahead L_A and each alternative A -> s_0 ... s_{k-1},
	// walk nullable prefix of s_0 ... s_{k-1}: for each nonterminal X = s_i,
	// propagate FIRST(s_{i+1}...) ∪ (L_A if s_{i+1}... is nullable) into X.
	for len(queue) > 0 {
		aName := queue[0]
		queue = queue[1:]
		inQueue[aName] = false
		laA := laByRule[aName]
		aProd := ctx.g.ByName[aName]
		if aProd == nil {
			continue
		}
		for _, alt := range aProd.Alternatives {
			for i := 0; i < len(alt.Symbols); i++ {
				sym := alt.Symbols[i]
				if sym.IsLiteral || !ctx.inClosure[sym.Name] {
					break
				}
				remFirst, remNull := firstPrecKeysOfSeq(alt.Symbols[i+1:], ctx.inClosure, ctx.nullable, ctx.first)
				if remNull {
					for tk := range laA {
						remFirst[tk] = true
					}
				}
				addLA(sym.Name, remFirst)
				if !ctx.nullable[sym.Name] {
					break
				}
			}
		}
	}

	// Check every empty (or all-nullable) alternative of every rule reached in
	// the LR(1) closure against its accumulated lookahead set.
	for ruleName, la := range laByRule {
		p := ctx.g.ByName[ruleName]
		if p == nil {
			continue
		}
		for _, alt := range p.Alternatives {
			if len(alt.Symbols) == 0 {
				if !checkRuleAgainstLA(alt, la) {
					return false
				}
				continue
			}
			_, allNull := firstPrecKeysOfSeq(alt.Symbols, ctx.inClosure, ctx.nullable, ctx.first)
			if allNull {
				if !checkRuleAgainstLA(alt, la) {
					return false
				}
			}
		}
	}
	return true
}
