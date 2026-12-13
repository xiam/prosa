package yaccimport

import (
	"fmt"
	"strings"
)

type listSpec struct {
	baseAlts [][]Symbol
	tails    [][]Symbol
}

// rewriteListFollowedByTailAndSuffix unifies own-tail (`L <tail>+` -> `L__plus`)
// and overlapping-suffix (`L <tail>* <clause|inline-suffix>`) rewriting under
// choicePolicy == "longest" so greedy separated lists do not consume a sibling
// clause that starts with the list's own separator and overlaps FIRST(tail[1:]).
//
// All moved-choice candidates are gated by a uniform continuation-boundary
// proof over reachableTerminals of every complete moved alternative, tail, and
// folded continuation so no specialized helper can consume a token required by
// a caller or outer FOLLOW(Q).
func rewriteListFollowedByTailAndSuffix(g *Grammar, roots []string, listGuardCtx *pureListGuardContext, exprSpecs map[string]ExprSpec) *Grammar {
	reach, inClosure := computeClosureWithExprs(g, roots, exprSpecs)
	origSingleTailLists := map[string]listSpec{}
	singleTailLists := map[string]listSpec{}
	for _, p := range reach {
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		if spec, ok := classifyPureListGuarded(p, listGuardCtx); ok && len(spec.tails) == 1 && len(spec.tails[0]) > 0 {
			origSingleTailLists[p.Name] = spec
			singleTailLists[p.Name] = spec
		}
	}
	if len(singleTailLists) == 0 {
		return g
	}

	nullable := computeNullableWithExprs(reach, inClosure, exprSpecs)
	first := computeExactFirstWithExprs(reach, inClosure, nullable, exprSpecs)
	follow := computeExactFollowWithExprs(reach, inClosure, nullable, singleTailLists, first, exprSpecs)

	cloned := cloneGrammar(g)
	inClosureLive := make(map[string]bool, len(inClosure))
	for k, v := range inClosure {
		inClosureLive[k] = v
	}

	seqNullable := func(syms []Symbol) bool {
		for _, sym := range syms {
			if sym.IsLiteral || !inClosureLive[sym.Name] || !nullable[sym.Name] {
				return false
			}
		}
		return true
	}

	firstOfSeq := func(syms []Symbol) map[string]bool {
		return firstOfSequence(syms, inClosureLive, nullable, first, nil)
	}

	reachesRule := func(from, target string) bool {
		visited := map[string]bool{}
		var stack []string
		pushRule := func(name string) {
			if !visited[name] {
				visited[name] = true
				stack = append(stack, name)
			}
		}
		visitSyms := func(syms []Symbol) bool {
			for _, sym := range syms {
				if sym.IsLiteral {
					continue
				}
				if sym.Name == target {
					return true
				}
				if inClosure[sym.Name] {
					pushRule(sym.Name)
				}
			}
			return false
		}
		pushRule(from)
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if spec, isExpr := exprSpecs[cur]; isExpr {
				if spec.Atom == target {
					return true
				}
				if inClosure[spec.Atom] {
					pushRule(spec.Atom)
				}
				for _, op := range spec.Ops {
					if !op.Token.IsLiteral {
						if op.Token.Name == target {
							return true
						}
						if inClosure[op.Token.Name] {
							pushRule(op.Token.Name)
						}
					}
					for _, alt := range op.TailAlts {
						if visitSyms(alt) {
							return true
						}
					}
				}
				continue
			}
			prod := g.ByName[cur]
			if prod == nil {
				continue
			}
			for _, alt := range prod.Alternatives {
				if visitSyms(alt.Symbols) {
					return true
				}
			}
		}
		return false
	}

	reachableTerminals := func(syms []Symbol) map[string]bool {
		out := map[string]bool{}
		visited := map[string]bool{}
		var walkSyms func([]Symbol)
		var walkRule func(string)
		walkRule = func(name string) {
			if visited[name] {
				return
			}
			visited[name] = true
			if spec, isExpr := exprSpecs[name]; isExpr {
				if inClosureLive[spec.Atom] {
					walkRule(spec.Atom)
				} else if spec.Atom != "" {
					out[spec.Atom] = true
				}
				for _, op := range spec.Ops {
					if op.Token.IsLiteral || !inClosureLive[op.Token.Name] {
						out[termKey(op.Token, nil)] = true
					} else {
						walkRule(op.Token.Name)
					}
					for _, alt := range op.TailAlts {
						walkSyms(alt)
					}
				}
				return
			}
			prod := cloned.ByName[name]
			if prod == nil {
				return
			}
			for _, alt := range prod.Alternatives {
				walkSyms(alt.Symbols)
			}
		}
		walkSyms = func(list []Symbol) {
			for _, sym := range list {
				if sym.IsLiteral || !inClosureLive[sym.Name] {
					out[termKey(sym, nil)] = true
					continue
				}
				walkRule(sym.Name)
			}
		}
		walkSyms(syms)
		return out
	}

	type overlapListInfo struct {
		tailContFirst  map[string]bool
		tailMovedTerms map[string]bool
	}
	overlapEligible := map[string]overlapListInfo{}
	for name, spec := range singleTailLists {
		if nullable[name] {
			continue
		}
		tail := spec.tails[0]
		if len(tail) < 2 {
			continue
		}
		if !tail[0].IsLiteral && inClosure[tail[0].Name] {
			continue
		}
		baseOK := len(spec.baseAlts) > 0
		for _, ba := range spec.baseAlts {
			if len(ba) == 0 || seqNullable(ba) {
				baseOK = false
				break
			}
		}
		if !baseOK || seqNullable(tail[1:]) {
			continue
		}
		tcf := firstOfSeq(tail[1:])
		if len(tcf) == 0 {
			continue
		}
		overlapEligible[name] = overlapListInfo{
			tailContFirst:  tcf,
			tailMovedTerms: reachableTerminals(tail),
		}
	}

	tailSeqFor := map[string]string{}
	ensureTailSeq := func(listName string, line int) string {
		if name, ok := tailSeqFor[listName]; ok {
			return name
		}
		spec := singleTailLists[listName]
		tail := spec.tails[0]
		actualTailSeq := reserveSynthProd(cloned, listName+"__plus_tail", line)
		tailSeqAlts := []Alternative{
			{Symbols: append(append([]Symbol(nil), tail...), Symbol{Name: actualTailSeq}), Line: line},
			{Symbols: append([]Symbol(nil), tail...), Line: line},
		}
		setSynthProdAlts(cloned, actualTailSeq, tailSeqAlts)
		inClosureLive[actualTailSeq] = true
		tailSeqFor[listName] = actualTailSeq
		return actualTailSeq
	}

	plusNameFor := map[string]string{}
	ensureMinTails := func(listName string, count int, line int) string {
		key := fmt.Sprintf("%s#%d", listName, count)
		if name, ok := plusNameFor[key]; ok {
			return name
		}
		spec := singleTailLists[listName]
		tail := spec.tails[0]
		actualTailSeq := ensureTailSeq(listName, line)
		plusAlts := make([]Alternative, 0, len(spec.baseAlts))
		for _, ba := range spec.baseAlts {
			syms := append([]Symbol(nil), ba...)
			for c := 1; c < count; c++ {
				syms = append(syms, tail...)
			}
			syms = append(syms, Symbol{Name: actualTailSeq})
			plusAlts = append(plusAlts, Alternative{Symbols: syms, Line: line})
		}
		synthBase := listName + "__plus"
		if count > 1 {
			synthBase = fmt.Sprintf("%s__plus_%d", listName, count)
		}
		actualPlus := addSynthProd(cloned, synthBase, line, plusAlts)
		inClosureLive[actualPlus] = true
		first[actualPlus] = first[listName]
		plusNameFor[key] = actualPlus
		return actualPlus
	}

	suffixHelperFor := map[string]string{}
	ensureWithSuffix := func(
		key, synthBase, listName string,
		count int,
		tail []Symbol,
		baseAlts [][]Symbol,
		clauseAlts [][]Symbol,
		xNullable bool,
		gamma []Symbol,
		line int,
	) string {
		if name, ok := suffixHelperFor[key]; ok {
			return name
		}
		actualWrap := reserveSynthProd(cloned, synthBase, line)
		actualTail := reserveSynthProd(cloned, actualWrap+"__tail", line)

		tailAlts := make([]Alternative, 0, 1+len(clauseAlts)+1)
		recSyms := append(append([]Symbol(nil), tail...), Symbol{Name: actualTail})
		tailAlts = append(tailAlts, Alternative{Symbols: recSyms, Line: line})
		for _, ca := range clauseAlts {
			syms := append(append([]Symbol(nil), ca...), gamma...)
			tailAlts = append(tailAlts, Alternative{Symbols: syms, Line: line})
		}
		if xNullable {
			syms := append(append([]Symbol(nil), tail...), gamma...)
			tailAlts = append(tailAlts, Alternative{Symbols: syms, Line: line})
		}
		setSynthProdAlts(cloned, actualTail, tailAlts)

		wrapAlts := make([]Alternative, 0, len(baseAlts)*2)
		for _, ba := range baseAlts {
			syms := append([]Symbol(nil), ba...)
			for c := 0; c < count; c++ {
				syms = append(syms, tail...)
			}
			syms = append(syms, Symbol{Name: actualTail})
			wrapAlts = append(wrapAlts, Alternative{Symbols: syms, Line: line})
		}
		if xNullable {
			for _, ba := range baseAlts {
				syms := append([]Symbol(nil), ba...)
				for c := 0; c < count; c++ {
					syms = append(syms, tail...)
				}
				syms = append(syms, gamma...)
				wrapAlts = append(wrapAlts, Alternative{Symbols: syms, Line: line})
			}
		}
		setSynthProdAlts(cloned, actualWrap, wrapAlts)

		inClosureLive[actualTail] = true
		inClosureLive[actualWrap] = true
		first[actualWrap] = first[listName]
		suffixHelperFor[key] = actualWrap
		return actualWrap
	}

	anyChanged := false
	rewrittenProd := map[string]bool{}
	inProgressProd := map[string]bool{}

	var rewriteProd func(name string)
	var rewriteSeq func(ownerName string, syms []Symbol, altPrec string, line int) ([]Symbol, bool)

	rewriteSeq = func(ownerName string, syms []Symbol, altPrec string, line int) ([]Symbol, bool) {
		cur := append([]Symbol(nil), syms...)
		changed := false

		// Scan left-to-right so an outer list's explicit tail copies are matched
		// before any inner list inside those tail copies can fold a trailing
		// delimiter across the outer tail boundary.
		for i := 0; i < len(cur); i++ {
			s := cur[i]
			if s.IsLiteral || s.Name == ownerName {
				continue
			}
			origSpec, ok := origSingleTailLists[s.Name]
			if !ok {
				continue
			}
			origTail := origSpec.tails[0]
			count := 0
			pos := i + 1
			for pos+len(origTail) <= len(cur) && symbolsHasPrefix(origTail, cur[pos:]) {
				count++
				pos += len(origTail)
			}

			// Ensure any nested own-tail/suffix rewrites inside the list's own
			// base/tail arms have run before copying them into synthetic helpers.
			spec := singleTailLists[s.Name]
			if !inProgressProd[s.Name] {
				rewriteProd(s.Name)
				if updatedL := cloned.ByName[s.Name]; updatedL != nil {
					if updatedSpec, ok2 := classifyPureListStruct(updatedL); ok2 && len(updatedSpec.tails) == 1 {
						spec = updatedSpec
						singleTailLists[s.Name] = updatedSpec
					}
				}
			}
			tail := spec.tails[0]

			rewritten := false
			if ovInfo, ovOK := overlapEligible[s.Name]; ovOK && pos < len(cur) {
				// Shape 1: trailing nonterminal clause `L tail^count X gamma`.
				xSym := cur[pos]
				if !xSym.IsLiteral && inClosure[xSym.Name] && xSym.Name != s.Name && xSym.Name != ownerName {
					if _, xIsExpr := exprSpecs[xSym.Name]; !xIsExpr {
						if g.ByName[xSym.Name] != nil && !reachesRule(xSym.Name, xSym.Name) && !reachesRule(xSym.Name, s.Name) && !inProgressProd[xSym.Name] {
							// Rewrite the non-recursive clause first so any nested own-tail
							// or overlapping-suffix lowering inside X is preserved when X's
							// alternatives are inlined into the Shape 1 helper.
							rewriteProd(xSym.Name)
							xProd := cloned.ByName[xSym.Name]
							xNullable := false
							xValid := xProd != nil
							hasOverlap := false
							var clauseAlts [][]Symbol
							if xProd != nil {
								for _, xAlt := range xProd.Alternatives {
									if xAlt.Prec != "" {
										xValid = false
										break
									}
									if len(xAlt.Symbols) == 0 {
										xNullable = true
										continue
									}
									if seqNullable(xAlt.Symbols) {
										xValid = false
										break
									}
									clauseAlts = append(clauseAlts, xAlt.Symbols)
									if len(xAlt.Symbols) >= 2 && xAlt.Symbols[0] == origTail[0] &&
										setsIntersectBool(firstOfSeq(xAlt.Symbols[1:]), ovInfo.tailContFirst) {
										hasOverlap = true
									}
								}
							}
							if xValid && hasOverlap && len(clauseAlts) > 0 {
								gamma := cur[pos+1:]
								followCtx := firstOfSeq(gamma)
								if len(gamma) == 0 || seqNullable(gamma) {
									addAllInto(followCtx, follow[ownerName])
								}
								suffixTerms := copyStringSet(ovInfo.tailMovedTerms)
								for _, ca := range clauseAlts {
									addAllInto(suffixTerms, reachableTerminals(ca))
								}
								basePrefix := listSuffixBase(s.Name, count, xSym.Name)
								if !setsIntersectBool(suffixTerms, followCtx) {
									// Case 1a: safe to leave gamma outside; share helper by (L, count, X).
									key := fmt.Sprintf("%s\x00%d\x001a\x00%s", s.Name, count, xSym.Name)
									wrapName := ensureWithSuffix(key, basePrefix, s.Name, count, tail, spec.baseAlts, clauseAlts, xNullable, nil, line)
									nextCur := make([]Symbol, 0, i+1+len(gamma))
									nextCur = append(nextCur, cur[:i]...)
									nextCur = append(nextCur, Symbol{Name: wrapName})
									nextCur = append(nextCur, gamma...)
									cur = nextCur
									changed = true
									rewritten = true
								} else if len(gamma) > 0 && !seqNullable(gamma) && altPrec == "" {
									// Case 1b: fold gamma into a context-keyed helper when all moved terminals
									// (including tail, every complete clause alternative, and gamma) are disjoint from FOLLOW(Q).
									foldedTerms := copyStringSet(suffixTerms)
									addAllInto(foldedTerms, reachableTerminals(gamma))
									if !setsIntersectBool(foldedTerms, follow[ownerName]) {
										rewrittenGamma, _ := rewriteSeq(ownerName, gamma, altPrec, line)
										key := fmt.Sprintf("%s\x00%d\x001b\x00%s\x00%s", s.Name, count, xSym.Name, canonicalSymbolsKey(rewrittenGamma))
										wrapName := ensureWithSuffix(key, basePrefix+"__ctx", s.Name, count, tail, spec.baseAlts, clauseAlts, xNullable, rewrittenGamma, line)
										nextCur := make([]Symbol, 0, i+1)
										nextCur = append(nextCur, cur[:i]...)
										nextCur = append(nextCur, Symbol{Name: wrapName})
										cur = nextCur
										changed = true
										rewritten = true
									}
								}
								// Case 1c: conservatively decline overlapping-suffix lowering for this site.
							}
						}
					}
				}

				// Shape 2: trailing inline suffix `L tail^count beta` (beta = cur[pos:]).
				if !rewritten && altPrec == "" {
					beta := cur[pos:]
					if len(beta) >= 2 && beta[0] == origTail[0] &&
						setsIntersectBool(firstOfSeq(beta[1:]), ovInfo.tailContFirst) {
						inlineTerms := copyStringSet(ovInfo.tailMovedTerms)
						addAllInto(inlineTerms, reachableTerminals(beta))
						if !setsIntersectBool(inlineTerms, follow[ownerName]) {
							// Rewrite any nested lists strictly inside beta[1:] before inlining beta.
							rewrittenBetaTail, _ := rewriteSeq(ownerName, beta[1:], altPrec, line)
							rewrittenBeta := append([]Symbol{beta[0]}, rewrittenBetaTail...)
							key := fmt.Sprintf("%s\x00%d\x002\x00%s", s.Name, count, canonicalSymbolsKey(rewrittenBeta))
							baseName := listSuffixBase(s.Name, count, "suffix")
							wrapName := ensureWithSuffix(key, baseName, s.Name, count, tail, spec.baseAlts, [][]Symbol{rewrittenBeta}, false, nil, line)
							nextCur := make([]Symbol, 0, i+1)
							nextCur = append(nextCur, cur[:i]...)
							nextCur = append(nextCur, Symbol{Name: wrapName})
							cur = nextCur
							changed = true
							rewritten = true
						}
					}
				}
			}

			// Pure own-tail fallback (exact existing L__plus behavior).
			if !rewritten && count > 0 {
				plusName := ensureMinTails(s.Name, count, line)
				nextCur := make([]Symbol, 0, i+1+len(cur)-pos)
				nextCur = append(nextCur, cur[:i]...)
				nextCur = append(nextCur, Symbol{Name: plusName})
				nextCur = append(nextCur, cur[pos:]...)
				cur = nextCur
				changed = true
			}
		}
		return cur, changed
	}

	rewriteProd = func(name string) {
		if rewrittenProd[name] || inProgressProd[name] {
			return
		}
		if _, isExpr := exprSpecs[name]; isExpr {
			rewrittenProd[name] = true
			return
		}
		p := cloned.ByName[name]
		if p == nil {
			rewrittenProd[name] = true
			return
		}
		inProgressProd[name] = true
		defer func() {
			inProgressProd[name] = false
			rewrittenProd[name] = true
		}()

		for ai := range p.Alternatives {
			nextSyms, changed := rewriteSeq(p.Name, p.Alternatives[ai].Symbols, p.Alternatives[ai].Prec, p.Alternatives[ai].Line)
			if changed {
				p.Alternatives[ai].Symbols = nextSyms
				anyChanged = true
			}
		}
	}

	for _, origP := range reach {
		rewriteProd(origP.Name)
	}
	if !anyChanged {
		return g
	}
	return cloned
}

func listSuffixBase(listName string, count int, suffixTag string) string {
	switch {
	case count == 0:
		return listName + "__with_" + suffixTag
	case count == 1:
		return listName + "__plus_with_" + suffixTag
	default:
		return fmt.Sprintf("%s__plus_%d_with_%s", listName, count, suffixTag)
	}
}

func canonicalSymbolsKey(syms []Symbol) string {
	var b strings.Builder
	for i, s := range syms {
		if i > 0 {
			b.WriteByte('\x1f')
		}
		if s.IsLiteral {
			b.WriteString("L:")
		} else {
			b.WriteString("N:")
		}
		b.WriteString(s.Name)
	}
	return b.String()
}

func copyStringSet(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k := range src {
		out[k] = true
	}
	return out
}

func addAllInto(dst, src map[string]bool) bool {
	changed := false
	for k := range src {
		if !dst[k] {
			dst[k] = true
			changed = true
		}
	}
	return changed
}

func setsIntersectBool(a, b map[string]bool) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

func computeExactFirstWithExprs(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	exprSpecs map[string]ExprSpec,
) map[string]map[string]bool {
	first := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		first[p.Name] = map[string]bool{}
	}
	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			dst := first[p.Name]
			if spec, isExpr := exprSpecs[p.Name]; isExpr {
				if inClosure[spec.Atom] {
					if addAllInto(dst, first[spec.Atom]) {
						changed = true
					}
				} else if spec.Atom != "" && !dst[spec.Atom] {
					dst[spec.Atom] = true
					changed = true
				}
				for _, op := range spec.Ops {
					if op.Form == "prefix" {
						tk := termKey(op.Token, nil)
						if !dst[tk] {
							dst[tk] = true
							changed = true
						}
					}
				}
				continue
			}
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] {
						tk := termKey(sym, nil)
						if !dst[tk] {
							dst[tk] = true
							changed = true
						}
						break
					}
					if addAllInto(dst, first[sym.Name]) {
						changed = true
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

func computeExactFollowWithExprs(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	listRules map[string]listSpec,
	first map[string]map[string]bool,
	exprSpecs map[string]ExprSpec,
) map[string]map[string]bool {
	follow := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		follow[p.Name] = map[string]bool{}
	}
	listTailFirst := make(map[string]map[string]bool, len(listRules))
	for name, spec := range listRules {
		tf := map[string]bool{}
		for _, tail := range spec.tails {
			addAllInto(tf, firstOfSequence(tail, inClosure, nullable, first, nil))
		}
		listTailFirst[name] = tf
	}
	processSeq := func(lhs string, syms []Symbol, afterFirst map[string]bool, afterCanBeEmpty bool) bool {
		changed := false
		trailer := copyStringSet(afterFirst)
		trailerCanBeEmpty := afterCanBeEmpty
		for i := len(syms) - 1; i >= 0; i-- {
			sym := syms[i]
			if !sym.IsLiteral && inClosure[sym.Name] {
				if addAllInto(follow[sym.Name], trailer) {
					changed = true
				}
				if trailerCanBeEmpty && addAllInto(follow[sym.Name], follow[lhs]) {
					changed = true
				}
				if nullable[sym.Name] {
					addAllInto(trailer, first[sym.Name])
				} else {
					trailer = copyStringSet(first[sym.Name])
					trailerCanBeEmpty = false
				}
			} else {
				trailer = map[string]bool{termKey(sym, nil): true}
				trailerCanBeEmpty = false
			}
		}
		return changed
	}

	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			if spec, isExpr := exprSpecs[p.Name]; isExpr {
				opAfter := map[string]bool{}
				for _, op := range spec.Ops {
					if op.Form != "prefix" {
						opAfter[termKey(op.Token, nil)] = true
					}
				}
				if inClosure[spec.Atom] {
					if addAllInto(follow[spec.Atom], opAfter) {
						changed = true
					}
					if addAllInto(follow[spec.Atom], follow[p.Name]) {
						changed = true
					}
				}
				for _, op := range spec.Ops {
					for _, alt := range op.TailAlts {
						if processSeq(p.Name, alt, opAfter, true) {
							changed = true
						}
					}
				}
				continue
			}
			if spec, ok := listRules[p.Name]; ok {
				tf := listTailFirst[p.Name]
				for _, ba := range spec.baseAlts {
					if processSeq(p.Name, ba, tf, true) {
						changed = true
					}
				}
				for _, ta := range spec.tails {
					if processSeq(p.Name, ta, tf, true) {
						changed = true
					}
				}
				continue
			}
			for _, alt := range p.Alternatives {
				if processSeq(p.Name, alt.Symbols, nil, true) {
					changed = true
				}
			}
		}
	}
	return follow
}

func classifyPureList(p *Production) (listSpec, bool) {
	return classifyPureListGuarded(p, nil)
}

func classifyPureListStruct(p *Production) (listSpec, bool) {
	var recAlts [][]Symbol
	var baseAlts [][]Symbol
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == p.Name {
			recAlts = append(recAlts, alt.Symbols)
		} else {
			baseAlts = append(baseAlts, alt.Symbols)
		}
	}
	if len(recAlts) == 0 || len(baseAlts) == 0 {
		return listSpec{}, false
	}
	for _, ba := range baseAlts {
		if referencesRule(ba, p.Name) {
			return listSpec{}, false
		}
	}
	for _, ra := range recAlts {
		if len(ra) < 2 || referencesRule(ra[1:], p.Name) {
			return listSpec{}, false
		}
	}
	tails := make([][]Symbol, 0, len(recAlts))
	for _, ra := range recAlts {
		tails = append(tails, ra[1:])
	}
	return listSpec{baseAlts: baseAlts, tails: tails}, true
}

func classifyPureListGuarded(p *Production, guard *pureListGuardContext) (listSpec, bool) {
	spec, ok := classifyPureListStruct(p)
	if !ok {
		return listSpec{}, false
	}
	hasPrec := false
	for _, alt := range p.Alternatives {
		if alt.Prec != "" {
			hasPrec = true
		}
	}
	if hasPrec && guard == nil {
		return listSpec{}, false
	}
	if guard != nil && !guard.canLowerPureList(p.Name) {
		return listSpec{}, false
	}
	return spec, true
}
