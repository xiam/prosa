package lemonimport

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
	_ = spec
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
