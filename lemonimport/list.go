package lemonimport

import "strings"

type listSpec struct {
	baseAlts [][]RHSSymbol
	tails    [][]RHSSymbol
	closer   string // end of an inner list in a delimited tail

	contextualItemEntry bool // one item base and one separated tail with a proved entry guard
	terminalFallback    bool // terminal tails with proved effective members and caller ownership
	nullablePrefix      *nullableListPrefix
	reducingEntry       bool // ordinary list entry proved through original same-lookahead reductions
}

func classifyPureListStruct(g *Grammar, p *Production) (listSpec, bool) {
	var spec listSpec
	hasRec := false
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) > 0 && len(alt.Symbols[0].Members) == 0 && alt.Symbols[0].Name == p.Name {
			hasRec = true
			tail := alt.Symbols[1:]
			if len(tail) == 0 {
				return listSpec{}, false
			}
			for i, sym := range tail {
				if !isSingleExprSelf(sym, p.Name) {
					continue
				}
				// The nested call must follow a consuming opener and have its
				// own closing token. The other tails are checked separately.
				if i != 1 || len(tail) != 3 || spec.closer != "" {
					return listSpec{}, false
				}
				open, openOK := expandTerminalMembers(g, tail[0])
				close, closeOK := expandTerminalMembers(g, tail[2])
				if !openOK || !closeOK || len(open) != 1 || len(close) != 1 || open[0] == close[0] {
					return listSpec{}, false
				}
				spec.closer = close[0]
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

func classifyPureListGuarded(g *Grammar, p *Production, ctx *pureListGuardContext, lrs []*lrModel) (listSpec, bool, error) {
	spec, ok := classifyPureListStruct(g, p)
	if !ok {
		return listSpec{}, false, nil
	}
	// Bounded terminal lists can use fallback members when their exact
	// shifts agree across all original states and the caller retains its tokens.
	if len(lrs) > 0 && terminalFallbackList(g, p, spec, ctx) {
		if err := checkListFallbackActions(p, spec, lrs); err != nil {
			return listSpec{}, false, err
		}
		spec.terminalFallback = true
		return spec, true, nil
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
							return listSpec{}, false, nil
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
								return listSpec{}, false, nil
							}
						}
					}
				}
			}
		}
	}
	if !pureListTailSoundForRule(g, p, spec, ctx) {
		return listSpec{}, false, nil
	}
	return spec, true, nil
}

func nestedListCall(p *Production) (Pos, bool) {
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) == 0 || !isSingleExprSelf(alt.Symbols[0], p.Name) {
			continue
		}
		for _, sym := range alt.Symbols[1:] {
			if isSingleExprSelf(sym, p.Name) {
				return sym.Pos, true
			}
		}
	}
	return Pos{}, false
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
