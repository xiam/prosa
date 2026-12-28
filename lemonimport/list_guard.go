package lemonimport

import (
	"slices"
	"sort"
)

// pureListGuardContext stores pre-lowering grammar-wide FOLLOW sets and
// precedence maps to guard pure left-recursive list desugaring.
type pureListGuardContext struct {
	follow      map[string]map[string]bool
	first       map[string]map[string]bool
	nullable    map[string]bool
	hasFallback map[string]bool
	pl          precLookup
}

func newPureListGuardContext(g *Grammar, roots []string) *pureListGuardContext {
	reach, inClosure := computeClosureOrdered(g, roots)
	nullable := computeNullableRaw(reach, inClosure)
	first := computeFirstRaw(reach, inClosure, nullable)
	follow := computeFollowRaw(reach, inClosure, roots, nullable, first)
	hasFB := make(map[string]bool, len(g.FallbackMap)*2)
	for src, dst := range g.FallbackMap {
		hasFB[src] = true
		hasFB[dst] = true
	}
	return &pureListGuardContext{
		follow:      follow,
		first:       first,
		nullable:    nullable,
		hasFallback: hasFB,
		pl:          buildPrecLookup(g),
	}
}

func computeNullableRaw(reach []*Production, inClosure map[string]bool) map[string]bool {
	nullable := make(map[string]bool, len(reach))
	changed := true
	for changed {
		changed = false
		for _, p := range reach {
			if nullable[p.Name] {
				continue
			}
			for _, alt := range p.Alternatives {
				allNull := true
				for _, sym := range alt.Symbols {
					if len(sym.Members) > 0 || !inClosure[sym.Name] || !nullable[sym.Name] {
						allNull = false
						break
					}
				}
				if allNull {
					nullable[p.Name] = true
					changed = true
					break
				}
			}
		}
	}
	return nullable
}

func computeFirstRaw(reach []*Production, inClosure map[string]bool, nullable map[string]bool) map[string]map[string]bool {
	first := make(map[string]map[string]bool, len(reach))
	for _, p := range reach {
		first[p.Name] = make(map[string]bool)
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reach {
			dst := first[p.Name]
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if len(sym.Members) > 0 {
						for _, m := range sym.Members {
							if !dst[m] {
								dst[m] = true
								changed = true
							}
						}
						break
					}
					if !inClosure[sym.Name] {
						if !dst[sym.Name] {
							dst[sym.Name] = true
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

func computeFollowRaw(reach []*Production, inClosure map[string]bool, roots []string, nullable map[string]bool, first map[string]map[string]bool) map[string]map[string]bool {
	follow := make(map[string]map[string]bool, len(reach))
	for _, p := range reach {
		follow[p.Name] = make(map[string]bool)
	}
	for _, r := range roots {
		if f := follow[r]; f != nil {
			f["$eof"] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reach {
			for _, alt := range p.Alternatives {
				for i, sym := range alt.Symbols {
					if len(sym.Members) > 0 || !inClosure[sym.Name] {
						continue
					}
					dst := follow[sym.Name]
					suffixNull := true
					for j := i + 1; j < len(alt.Symbols); j++ {
						ns := alt.Symbols[j]
						if len(ns.Members) > 0 {
							for _, m := range ns.Members {
								if !dst[m] {
									dst[m] = true
									changed = true
								}
							}
							suffixNull = false
							break
						}
						if !inClosure[ns.Name] {
							if !dst[ns.Name] {
								dst[ns.Name] = true
								changed = true
							}
							suffixNull = false
							break
						}
						for k := range first[ns.Name] {
							if !dst[k] {
								dst[k] = true
								changed = true
							}
						}
						if !nullable[ns.Name] {
							suffixNull = false
							break
						}
					}
					if suffixNull {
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

// pureListTailSoundForRule verifies using pre-lowering grammar FOLLOW sets and
// Lemon rule precedence that desugaring P: P tail | base into right-iterative
// repetition preserves LALR(1) boundary semantics without over-consuming
// FOLLOW tokens or hiding S/R/fallback interactions.
func pureListTailSoundForRule(g *Grammar, p *Production, spec listSpec, ctx *pureListGuardContext) bool {
	if ctx == nil {
		return spec.closer == ""
	}
	if spec.closer != "" {
		// Delimited lists already have an explicit caller-boundary check.
		// The LR shift and reduction checks cover fallback and precedence.
		return true
	}
	// Do not desugar a rule if any symbol in its alternatives touches %token_class
	// or %fallback directly; let LALR-guided lowering inspect exact transitions.
	for _, alt := range p.Alternatives {
		for _, sym := range alt.Symbols {
			if len(sym.Members) > 0 || g.ClassByName[sym.Name] != nil || ctx.hasFallback[sym.Name] {
				return false
			}
			if _, isFB := g.FallbackMap[sym.Name]; isFB {
				return false
			}
		}
		if alt.Prec != "" {
			return false
		}
	}

	follow := ctx.follow[p.Name]
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) == 0 || len(alt.Symbols[0].Members) > 0 || alt.Symbols[0].Name != p.Name {
			continue
		}
		tail := alt.Symbols[1:]
		firstTail := seqFirstRaw(g, tail, ctx)
		rLvl, rAssoc, _, _ := lemonRulePrec(g, ctx.pl, alt)
		for tok := range follow {
			if tok == "$eof" {
				continue
			}
			if !firstTail[tok] {
				continue
			}
			if resolves, shifts := lemonShiftsOverRulePrec(ctx.pl, tok, rLvl, rAssoc); resolves && !shifts {
				return false
			}
		}
	}
	return true
}

func seqFirstRaw(g *Grammar, syms []RHSSymbol, ctx *pureListGuardContext) map[string]bool {
	out := make(map[string]bool)
	for _, s := range syms {
		if len(s.Members) > 0 {
			for _, m := range s.Members {
				out[m] = true
			}
			break
		}
		if g.ByName[s.Name] == nil {
			out[s.Name] = true
			break
		}
		for k := range ctx.first[s.Name] {
			out[k] = true
		}
		if !ctx.nullable[s.Name] {
			break
		}
	}
	return out
}

// terminalFallbackList selects the terminal-only shapes for which each
// repeated step can be checked at its original LR position. Ordinary lists
// must start with a consuming base. Delimited lists can also have an empty base.
func terminalFallbackList(g *Grammar, p *Production, spec listSpec, ctx *pureListGuardContext) bool {
	if ctx == nil || len(g.FallbackMap) == 0 {
		return false
	}
	usesFallback := false
	for _, alt := range p.Alternatives {
		if spec.closer == "" && alt.Prec != "" {
			return false
		}
		syms := alt.Symbols
		if len(syms) > 0 && isSingleExprSelf(syms[0], p.Name) {
			syms = syms[1:]
		}
		switch len(syms) {
		case 0:
			if spec.closer == "" {
				return false
			}
		case 1:
		case 3:
			if spec.closer == "" || !isSingleExprSelf(syms[1], p.Name) {
				return false
			}
			syms = []RHSSymbol{syms[0], syms[2]}
		default:
			return false
		}
		for _, sym := range syms {
			members, terminal := expandTerminalMembers(g, sym)
			if !terminal {
				return false
			}
			for _, member := range members {
				usesFallback = usesFallback || ctx.hasFallback[member]
			}
		}
	}
	return usesFallback
}

type listTerminalStep struct {
	alternative int
	position    int
}

// checkListFallbackActions checks the same slots that the lowerer later
// expands. Each slot has one emitted member set, so every root and LR state
// reaching it must agree on the original terminal shifts.
func checkListFallbackActions(p *Production, spec listSpec, lrs []*lrModel) error {
	accepted := make(map[listTerminalStep][]string)
	for _, lr := range lrs {
		for state, items := range lr.states {
			for _, item := range items {
				rule := lr.rules[item.rule]
				if rule.lhs != p.Name {
					continue
				}
				if item.dot == len(rule.rhs) {
					// This includes an empty delimited base followed by an
					// effective tail shift on the same fallback lookahead.
					for term := 0; term <= lr.termEOF; term++ {
						if lr.reductionBlocked(state, rule, term) {
							action, hit := lr.actionAt(state, term)
							return newSourceError(rule.lhsPos, "list %s from root %s cannot reduce on %s: %s wins", p.Name, lr.root, lr.termName(term), lr.describeAction(state, action, hit))
						}
					}
					continue
				}
				symbol := lr.syms[rule.rhs[item.dot]]
				if symbol.kind == lrSymNT {
					continue
				}
				pos := rule.rhsPos[item.dot]
				for _, term := range symbol.members {
					if !lr.shiftedSymbol(state, term, symbol.id) {
						action, hit := lr.actionAt(state, term)
						return newSourceError(pos, "list %s from root %s cannot shift %s: %s wins", p.Name, lr.root, lr.termName(term), lr.describeAction(state, action, hit))
					}
				}
				tailHead := item.dot == 1 && lr.syms[rule.rhs[0]].name == p.Name
				var members []string
				for term, name := range lr.terms {
					if !lr.shiftedSymbol(state, term, symbol.id) {
						continue
					}
					members = append(members, name)
					if tailHead {
						if err := checkListTailOwnership(lr, rule, state, term); err != nil {
							return err
						}
					}
				}
				sort.Strings(members)
				step := listTerminalStep{rule.altIdx, item.dot}
				if previous, ok := accepted[step]; ok && !slices.Equal(previous, members) {
					return newSourceError(pos, "list %s from root %s has incompatible effective members at %s: %v and %v", p.Name, lr.root, symbol.name, previous, members)
				}
				accepted[step] = members
			}
		}
	}

	return checkListFallbackStarts(p, spec, accepted)
}

// A shared shift advances the caller as well as the repeated item. Greedy
// repetition cannot assign that shift to the caller. A nullable caller may
// also need to reduce on the same lookahead before it can consume the token.
func checkListTailOwnership(lr *lrModel, rule lrRule, state, term int) error {
	action, hit := lr.actionAt(state, term)
	for _, item := range lr.states[state] {
		caller := lr.rules[item.rule]
		if caller.lhs == rule.lhs {
			continue
		}
		if item.dot < len(caller.rhs) {
			if lr.actionShiftsSymbol(state, action, hit, caller.rhs[item.dot]) {
				pos := caller.rhsPos[item.dot]
				return newSourceError(rule.rhsPos[1], "list %s from root %s shares tail token %s with caller %s at %s:%d:%d", rule.lhs, lr.root, lr.termName(term), caller.lhs, pos.File, pos.Line, pos.Col)
			}
		} else if lr.reductionExpected(state, caller.id, term) {
			pos := caller.lhsPos
			return newSourceError(rule.rhsPos[1], "list %s from root %s shifts tail token %s before caller reduction of %s at %s:%d:%d", rule.lhs, lr.root, lr.termName(term), caller.lhs, pos.File, pos.Line, pos.Col)
		}
	}
	return nil
}

func checkListFallbackStarts(p *Production, spec listSpec, accepted map[listTerminalStep][]string) error {
	bases := make(map[string]bool)
	tails := make(map[string]bool)
	for idx, alt := range p.Alternatives {
		if len(alt.Symbols) == 0 {
			continue
		}
		start := 0
		starts := bases
		if isSingleExprSelf(alt.Symbols[0], p.Name) {
			start = 1
			starts = tails
		}
		for _, member := range accepted[listTerminalStep{idx, start}] {
			if starts[member] || member == spec.closer {
				return newSourceError(alt.Symbols[start].Pos, "list %s overlaps an effective list start or closer on %s", p.Name, member)
			}
			starts[member] = true
		}
	}
	if spec.closer != "" {
		for idx, alt := range p.Alternatives {
			for _, member := range accepted[listTerminalStep{idx, 0}] {
				if tails[member] {
					return newSourceError(alt.Symbols[0].Pos, "delimited list %s base overlaps an effective tail on %s", p.Name, member)
				}
			}
		}
	}
	return nil
}

// checkDelimitedList proves that a greedy tail can consume neither the
// caller's closing token nor the first token of a different tail. Inside
// the repeated group the same condition holds recursively.
func checkDelimitedList(g *Grammar, p *Production, spec listSpec, reachable []*Production) error {
	pos := Pos{File: g.Filename, Line: p.Line, Col: p.Col}
	starts := make(map[string]bool)
	for _, tail := range spec.tails {
		if len(tail) != 1 && len(tail) != 3 {
			return newSourceError(tail[0].Pos, "delimited list %s requires a single terminal step or an open/list/close tail", p.Name)
		}
		if len(tail) == 3 && !isSingleExprSelf(tail[1], p.Name) {
			return newSourceError(tail[0].Pos, "delimited list %s requires a single terminal step or an open/list/close tail", p.Name)
		}
		members, terminal := expandTerminalMembers(g, tail[0])
		if !terminal {
			return newSourceError(tail[0].Pos, "delimited list %s has a nonterminal tail head", p.Name)
		}
		for _, m := range members {
			if m == spec.closer || starts[m] {
				return newSourceError(tail[0].Pos, "delimited list %s tail overlaps another tail or the closing token on %s", p.Name, m)
			}
			starts[m] = true
		}
	}
	for _, base := range spec.baseAlts {
		if len(base) == 0 {
			continue
		}
		if len(base) != 1 {
			return newSourceError(base[0].Pos, "delimited list %s requires an empty or single-terminal base", p.Name)
		}
		members, terminal := expandTerminalMembers(g, base[0])
		if !terminal {
			return newSourceError(base[0].Pos, "delimited list %s requires an empty or single-terminal base", p.Name)
		}
		for _, m := range members {
			if m == spec.closer || starts[m] {
				return newSourceError(base[0].Pos, "delimited list %s base overlaps a tail or the closing token on %s", p.Name, m)
			}
		}
	}
	for src, dst := range g.FallbackMap {
		if src == spec.closer || dst == spec.closer {
			return newSourceError(pos, "delimited list %s closing token %s participates in %%fallback", p.Name, spec.closer)
		}
	}
	for _, caller := range reachable {
		if caller == p {
			continue
		}
		for _, alt := range caller.Alternatives {
			for i, sym := range alt.Symbols {
				if !isSingleExprSelf(sym, p.Name) {
					continue
				}
				if i+1 < len(alt.Symbols) {
					members, terminal := expandTerminalMembers(g, alt.Symbols[i+1])
					if terminal && len(members) == 1 && members[0] == spec.closer {
						continue
					}
				}
				return newSourceError(sym.Pos, "delimited list %s requires caller %s to continue with closing token %s to prove tail ownership", p.Name, caller.Name, spec.closer)
			}
		}
	}
	return nil
}

// A reduction can inherit precedence from inside an item. Only defer to
// the guarded list path when every apparent postfix repeats a base item
// after the same unranked separator. Keep explicit overrides on the
// expression path.
func repeatedItemSeparator(arms []classifiedExprArm, g *Grammar, pl precLookup) string {
	var separator string
	for _, arm := range arms {
		if arm.alt.Prec != "" {
			return ""
		}
		if arm.kind == armAtom {
			continue
		}
		if arm.kind != armPostfix || len(arm.opSyms) < 2 {
			return ""
		}
		tokens, ok := expandTerminalMembers(g, arm.opSyms[0])
		if !ok || len(tokens) != 1 {
			return ""
		}
		if _, _, ranked := pl.tokenPrec(tokens[0]); ranked {
			return ""
		}
		if separator != "" && separator != tokens[0] {
			return ""
		}
		separator = tokens[0]
		if !slices.ContainsFunc(arms, func(base classifiedExprArm) bool {
			return base.kind == armAtom && slices.EqualFunc(base.alt.Symbols, arm.opSyms[1:], func(a, b RHSSymbol) bool {
				return a.Name == b.Name && slices.Equal(a.Members, b.Members)
			})
		}) {
			return ""
		}
	}
	return separator
}

// FOLLOW(list) includes its own recursive separator. Inspect only external
// calls, including the caller's FOLLOW when the suffix can be empty.
func checkItemBoundary(g *Grammar, reach []*Production, ctx *pureListGuardContext, name, sep string) error {
	overlaps := func(set map[string]bool) bool {
		if set[sep] {
			return true
		}
		for token := range set {
			if class := g.ClassByName[token]; class != nil && slices.Contains(class.Members, sep) {
				return true
			}
		}
		return false
	}
	for _, caller := range reach {
		if caller.Name == name {
			continue
		}
		for _, alt := range caller.Alternatives {
			for i, s := range alt.Symbols {
				if !isSingleExprSelf(s, name) {
					continue
				}
				rest := alt.Symbols[i+1:]
				if overlaps(seqFirstRaw(g, rest, ctx)) || (sequenceIsNullable(g, rest, ctx.nullable) && overlaps(ctx.follow[caller.Name])) {
					return newSourceError(s.Pos, "caller %s can consume separator %s of list %s", caller.Name, sep, name)
				}
			}
		}
	}
	return nil
}
