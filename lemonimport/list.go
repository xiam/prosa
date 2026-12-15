package lemonimport

import "strings"

type listSpec struct {
	baseAlts [][]RHSSymbol
	tails    [][]RHSSymbol
}

func classifyPureListStruct(p *Production) (listSpec, bool) {
	var spec listSpec
	hasRec := false
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) > 0 && len(alt.Symbols[0].Members) == 0 && alt.Symbols[0].Name == p.Name {
			hasRec = true
			tail := alt.Symbols[1:]
			if len(tail) == 0 {
				return listSpec{}, false
			}
			for _, sym := range tail {
				if len(sym.Members) == 0 && sym.Name == p.Name {
					return listSpec{}, false
				}
			}
			spec.tails = append(spec.tails, tail)
			continue
		}
		for _, sym := range alt.Symbols {
			if len(sym.Members) == 0 && sym.Name == p.Name {
				return listSpec{}, false
			}
		}
		spec.baseAlts = append(spec.baseAlts, alt.Symbols)
	}
	if !hasRec || len(spec.baseAlts) == 0 || len(spec.tails) == 0 {
		return listSpec{}, false
	}
	return spec, true
}

func classifyPureListGuarded(g *Grammar, p *Production, ctx *pureListGuardContext, lrs []*lrModel) (listSpec, bool) {
	spec, ok := classifyPureListStruct(p)
	if !ok {
		return listSpec{}, false
	}
	// Do not desugar as a plain list if any LR automaton has blocked
	// shifts/reduces inside p (e.g. non-expr S/R, R/R, or fallback overrides).
	for _, lr := range lrs {
		if lr == nil {
			continue
		}
		for st, items := range lr.states {
			for _, it := range items {
				r := lr.rules[it.rule]
				if r.lhs != p.Name {
					continue
				}
				if it.dot == len(r.rhs) {
					vec := lr.la[st][r.id]
					for t := 0; t <= lr.termEOF; t++ {
						if vec != nil && vec[t] && !lr.effective[st][t].equal(lrAction{kind: actReduce, ruleID: r.id}) {
							return listSpec{}, false
						}
					}
				} else {
					sid := r.rhs[it.dot]
					sym := lr.syms[sid]
					nextSt, hasTrans := lr.transitions[st][sid]
					if !hasTrans {
						continue
					}
					if sym.kind != lrSymNT {
						for t := 0; t < len(lr.terms); t++ {
							inMem := false
							for _, m := range sym.members {
								if m == t {
									inMem = true
									break
								}
							}
							sh := lr.effective[st][t].kind == actShift && lr.effective[st][t].nextState == nextSt
							if inMem != sh {
								return listSpec{}, false
							}
						}
					}
				}
			}
		}
	}
	if !pureListTailSoundForRule(g, p, spec, ctx) {
		return listSpec{}, false
	}
	return spec, true
}

func hasDirectLeftRec(p *Production) bool {
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) > 0 && len(alt.Symbols[0].Members) == 0 && alt.Symbols[0].Name == p.Name {
			return true
		}
	}
	return false
}

// expandSingleTokenRewrites keeps simple token lists unambiguous when emitted.
func expandSymbolRewrites(alts []string) string {
	return strings.Join(alts, " | ")
}
