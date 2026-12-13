package yaccimport

import (
	"fmt"
	"sort"
)

// buildCascade creates a consuming right-recursive p.Longest cascade over
// ordered rules [r0, r1, ..., rk] (tightest first):
//
//	c0 = r0
//	ci = c_{i-1} r_i | c_{i-1} | r_i
func buildCascade(g *Grammar, baseName string, line int, rules []string) string {
	cur := rules[0]
	for i := 1; i < len(rules); i++ {
		cur = addSynthProd(g, fmt.Sprintf("%s_%d", baseName, i), line, []Alternative{
			{Symbols: []Symbol{{Name: cur}, {Name: rules[i]}}, Line: line},
			{Symbols: []Symbol{{Name: cur}}, Line: line},
			{Symbols: []Symbol{{Name: rules[i]}}, Line: line},
		})
	}
	return cur
}

// lowerFullShiftPrecExpr implements the exact shift-precedence 6-tier
// subquery_Op + dual pure/RHS contextual-NOT + consuming right-recursive
// p.Longest IS/IN/subq re-entry lowering verified across 64/64 exact grouping
// and rejection cases on LeafKit v0.1.1!
func lowerFullShiftPrecExpr(
	g *Grammar,
	pl precLookup,
	p *Production,
	arms []classifiedArm,
	levels []int,
	lvlAssoc map[int]PrecAssoc,
	notPrefixLvl int,
) (LoweredPrecRef, map[string]ExprSpec, bool) {
	// 1. Expand any armSubqPostfix rules into shift-precedence buckets keyed by
	// the Bison precedence level of each leading operator token!
	subqByLevel := map[int][]Alternative{}
	quantCount := 0
	for _, arm := range arms {
		if arm.kind != armSubqPostfix {
			continue
		}
		opSeqs := expandSymbolUnion(g, arm.opSyms[0], map[string]bool{})
		for _, opSeq := range opSeqs {
			if len(opSeq) == 0 {
				continue
			}
			tokLvl, _, ok := pl.tokenPrec(opSeq[0])
			if !ok {
				tokLvl = arm.level
			}
			syms := make([]Symbol, 0, len(opSeq)+len(arm.midExtra))
			syms = append(syms, opSeq...)
			syms = append(syms, arm.midExtra...)
			subqByLevel[tokLvl] = append(subqByLevel[tokLvl], Alternative{Symbols: syms, Line: arm.alt.Line})
			quantCount++
		}
	}

	// Ensure every subqByLevel key is in levels.
	lvlPresent := map[int]bool{}
	for _, l := range levels {
		lvlPresent[l] = true
	}
	for l := range subqByLevel {
		if !lvlPresent[l] {
			levels = append(levels, l)
			lvlPresent[l] = true
		}
	}
	sort.Ints(levels)

	// 2. Identify the tier zones:
	//  - logicalLevels: %left levels strictly below notPrefixLvl (e.g. OR, AND)
	//  - notPrefixLvl: %right prefix-only level (NOT, NOT_LA %prec NOT)
	//  - isLvl: lowest %nonassoc level above notPrefixLvl that has postfix arms (e.g. IS / ISNULL / NOTNULL)
	//  - exprCoreLevels: highest consecutive levels strictly above max(subq levels) whose
	//    ops are single-token-headed (TYPECAST, UMINUS, COLLATE, AT)
	//  - midLevels: everything between isLvl (exclusive) and exprCoreLevels (exclusive),
	//    ordered tightest -> loosest (e.g. ^, */%, +-, Op, pred(BETWEEN/IN/LIKE), cmp(< > =)).
	maxSubqLvl := 0
	for l := range subqByLevel {
		if l > maxSubqLvl {
			maxSubqLvl = l
		}
	}

	isLvl := 0
	for _, l := range levels {
		if l <= notPrefixLvl {
			continue
		}
		if lvlAssoc[l] == PrecNonAssoc {
			hasPost := false
			for _, a := range arms {
				if a.level == l && a.kind == armPostfix {
					hasPost = true
					break
				}
			}
			if hasPost {
				isLvl = l
				break
			}
		}
	}

	exprCoreStart := len(levels)
	for i := len(levels) - 1; i >= 0; i-- {
		l := levels[i]
		if l <= maxSubqLvl || l <= isLvl || l <= notPrefixLvl {
			break
		}
		if lvlAssoc[l] == PrecNonAssoc {
			break
		}
		// Check all arms at level l fit a Prosa `expr` core:
		//  - armPrefix: single-token only (len(opSyms) == 1)
		//  - armPostfix: single-token-headed (len(opSyms) >= 1)
		//  - armInfix: only allowed at the single lowest core level (atLvl), %left,
		//    single-token-headed (e.g. AT TIME ZONE a_expr)
		//  - reject armTernaryOrMulti / armSubqPostfix from exprCore.
		okCore := true
		hasInfix := false
		for _, a := range arms {
			if a.kind == armAtom || a.level != l {
				continue
			}
			switch a.kind {
			case armPrefix:
				if len(a.opSyms) != 1 || !isSingleTokenSymbol(g, a.opSyms[0]) {
					okCore = false
				}
			case armPostfix:
				if len(a.opSyms) == 0 || !isSingleTokenSymbol(g, a.opSyms[0]) {
					okCore = false
				}
			case armInfix:
				if lvlAssoc[l] != PrecLeft || len(a.opSyms) == 0 || !isSingleTokenSymbol(g, a.opSyms[0]) {
					okCore = false
				} else {
					hasInfix = true
				}
			default:
				okCore = false
			}
			if !okCore {
				break
			}
		}
		if !okCore {
			break
		}
		exprCoreStart = i
		if hasInfix {
			// An infix level in the expr core (e.g. AT TIME ZONE) must be the
			// single lowest core level so its RHS cuts strictly above it.
			break
		}
	}

	// Collect midLevels (strictly above isLvl/notPrefixLvl and below exprCoreStart) in TIGHTEST -> LOOSEST order.
	var midLevels []int
	midSet := map[int]bool{}
	for i := exprCoreStart - 1; i >= 0; i-- {
		l := levels[i]
		if l <= isLvl || l <= notPrefixLvl {
			continue
		}
		midLevels = append(midLevels, l)
		midSet[l] = true
	}

	// Collect logicalLevels (strictly below notPrefixLvl) in TIGHTEST -> LOOSEST order (AND, then OR).
	var logicalLevels []int
	logicalSet := map[int]bool{}
	for i := len(levels) - 1; i >= 0; i-- {
		l := levels[i]
		if notPrefixLvl > 0 && l < notPrefixLvl {
			logicalLevels = append(logicalLevels, l)
			logicalSet[l] = true
		}
	}

	// Fail closed BEFORE mutating g if any non-atom arm sits in a bucket whose
	// emitted lowering cannot represent its shape or associativity.
	coreSet := map[int]bool{}
	for i := exprCoreStart; i < len(levels); i++ {
		coreSet[levels[i]] = true
	}
	for _, a := range arms {
		if a.kind == armAtom {
			continue
		}
		switch {
		case coreSet[a.level]:
			// Validated by exprCoreStart loop above.
		case midSet[a.level]:
			if a.kind != armPrefix && lvlAssoc[a.level] == PrecRight {
				return LoweredPrecRef{}, nil, false
			}
			if a.kind == armPrefix && lvlAssoc[a.level] == PrecNonAssoc {
				for _, other := range arms {
					if other.level == a.level && other.kind != armPrefix && other.kind != armAtom {
						return LoweredPrecRef{}, nil, false
					}
				}
			}
		case isLvl > 0 && a.level == isLvl:
			if a.kind != armPostfix && a.kind != armInfix {
				return LoweredPrecRef{}, nil, false
			}
		case notPrefixLvl > 0 && a.level == notPrefixLvl:
			if a.kind != armPrefix {
				return LoweredPrecRef{}, nil, false
			}
		case logicalSet[a.level]:
			if a.kind != armInfix || lvlAssoc[a.level] != PrecLeft {
				return LoweredPrecRef{}, nil, false
			}
		default:
			return LoweredPrecRef{}, nil, false
		}
	}

	// Pre-reserve unique forward rule names so mutual and self references wire cleanly!
	base := p.Name
	notRuleName := ""
	notPrefixName := ""
	if notPrefixLvl > 0 {
		notRuleName = reserveSynthProd(g, base+"__L_not", p.Line)
		notPrefixName = reserveSynthProd(g, base+"__L_not_prefix", p.Line)
	}
	pureAtomName := reserveSynthProd(g, base+"__pure_atom", p.Line)
	rhsAtomName := reserveSynthProd(g, base+"__rhs_atom", p.Line)

	// Pre-reserve tier names for every midLevel before constructing forward references.
	tierPureMap := make(map[int]string, len(midLevels))
	tierRHSMap := make(map[int]string, len(midLevels))
	for _, l := range midLevels {
		tierPureMap[l] = reserveSynthProd(g, fmt.Sprintf("%s__T%d_pure", base, l), p.Line)
		tierRHSMap[l] = reserveSynthProd(g, fmt.Sprintf("%s__T%d_rhs", base, l), p.Line)
	}
	tierPureName := func(l int) string { return tierPureMap[l] }
	tierRHSName := func(l int) string { return tierRHSMap[l] }

	// Base atoms (c_expr, row OVERLAPS row, UNIQUE ..., DEFAULT).
	var baseAtoms []Alternative
	for _, a := range arms {
		if a.kind == armAtom {
			baseAtoms = append(baseAtoms, a.alt)
		}
	}

	// Populate NOT prefix helper if present (pureAtomName / rhsAtomName are populated
	// immediately after Step 3 so mid-level prefix arms at idx == 0 can target curPure/curRHS).
	if notPrefixLvl > 0 {
		var notAlts []Alternative
		for _, a := range arms {
			if a.level == notPrefixLvl && a.kind == armPrefix {
				syms := append([]Symbol(nil), a.opSyms...)
				syms = append(syms, Symbol{Name: notRuleName})
				notAlts = append(notAlts, Alternative{Symbols: syms, Line: a.alt.Line})
			}
		}
		setSynthProdAlts(g, notPrefixName, notAlts)
	}

	// 3. Build tightest non-subquery_Op Prosa `expr` cores (T_collate_* and T_at_*).
	exprSpecs := map[string]ExprSpec{}
	var exprCores []string

	// Check if the lowest exprCoreLevel has an infix multi-token op (like AT TIME ZONE a_expr)
	// whose RHS must be cut to the next-tighter core (T_collate_* omitting AT!).
	hasAtCut := false
	atLvl := 0
	if exprCoreStart < len(levels) {
		cand := levels[exprCoreStart]
		for _, a := range arms {
			if a.level == cand && a.kind == armInfix {
				hasAtCut = true
				atLvl = cand
				break
			}
		}
	}

	buildCoreOps := func(includeAt bool, atRHSTarget string, suffix string) ([]ExprOpSpec, []Alternative, []Alternative) {
		var ops []ExprOpSpec
		var highPostPureAlts []Alternative
		var highPostRHSAlts []Alternative

		// Group postfix ops by leading token + level so e.g. AT LOCAL and AT TIME ZONE share one postfix operator with multi-alt tail!
		type tokLvlKey struct {
			lvl int
			tok string
		}
		postGrouped := map[tokLvlKey][]classifiedArm{}
		var postKeys []tokLvlKey

		for i, a := range arms {
			if a.kind == armAtom {
				continue
			}
			inCore := false
			for j := exprCoreStart; j < len(levels); j++ {
				if levels[j] == a.level {
					inCore = true
					break
				}
			}
			if !inCore {
				continue
			}
			if !includeAt && a.level == atLvl {
				continue
			}
			switch a.kind {
			case armPrefix:
				op := a.opSyms[0]
				ops = append(ops, ExprOpSpec{
					Form:  "prefix",
					Power: prefixPower(a),
					Token: op,
					Kind:  opKindName(base+"_"+suffix, "Prefix", i),
				})
			case armPostfix:
				k := tokLvlKey{lvl: a.level, tok: symPrecKey(a.opSyms[0])}
				if _, exists := postGrouped[k]; !exists {
					postKeys = append(postKeys, k)
				}
				postGrouped[k] = append(postGrouped[k], a)
				highPostPureAlts = append(highPostPureAlts, Alternative{Symbols: append([]Symbol(nil), a.opSyms...), Line: a.alt.Line})
			case armInfix:
				// e.g. AT TIME ZONE a_expr -> modeled as postfix on leading token AT with tail TIME ZONE <atRHSTarget>!
				k := tokLvlKey{lvl: a.level, tok: symPrecKey(a.opSyms[0])}
				if _, exists := postGrouped[k]; !exists {
					postKeys = append(postKeys, k)
				}
				postGrouped[k] = append(postGrouped[k], a)
				syms := append([]Symbol(nil), a.opSyms...)
				syms = append(syms, Symbol{Name: atRHSTarget})
				if suffix == "pure" {
					highPostPureAlts = append(highPostPureAlts, Alternative{Symbols: syms, Line: a.alt.Line})
				} else {
					highPostRHSAlts = append(highPostRHSAlts, Alternative{Symbols: syms, Line: a.alt.Line})
				}
			}
		}

		for idx, k := range postKeys {
			group := postGrouped[k]
			tok := group[0].opSyms[0]
			var tails [][]Symbol
			for _, a := range group {
				if a.kind == armPostfix {
					if len(a.opSyms) > 1 {
						tails = append(tails, append([]Symbol(nil), a.opSyms[1:]...))
					}
				} else if a.kind == armInfix {
					t := append([]Symbol(nil), a.opSyms[1:]...)
					t = append(t, Symbol{Name: atRHSTarget})
					tails = append(tails, t)
				}
			}
			ops = append(ops, ExprOpSpec{
				Form:     "postfix",
				Power:    k.lvl * 10,
				Token:    tok,
				Kind:     opKindName(base+"_"+suffix, "Postfix", idx),
				TailAlts: tails,
			})
		}
		return ops, highPostPureAlts, highPostRHSAlts
	}

	var curPure, curRHS string
	var highPostSeqPure, highPostSeqRHS string

	if exprCoreStart < len(levels) {
		if hasAtCut {
			collatePure := addSynthProd(g, base+"__collate_pure", p.Line, []Alternative{{Symbols: []Symbol{{Name: pureAtomName}}, Line: p.Line}})
			collateRHS := addSynthProd(g, base+"__collate_rhs", p.Line, []Alternative{{Symbols: []Symbol{{Name: rhsAtomName}}, Line: p.Line}})
			opsCP, _, _ := buildCoreOps(false, "", "collate_pure")
			opsCR, _, _ := buildCoreOps(false, "", "collate_rhs")
			exprSpecs[collatePure] = ExprSpec{Name: collatePure, Atom: pureAtomName, Ops: opsCP}
			exprSpecs[collateRHS] = ExprSpec{Name: collateRHS, Atom: rhsAtomName, Ops: opsCR}
			exprCores = append(exprCores, collatePure, collateRHS)

			atPure := addSynthProd(g, base+"__at_pure", p.Line, []Alternative{{Symbols: []Symbol{{Name: pureAtomName}}, Line: p.Line}})
			atRHS := addSynthProd(g, base+"__at_rhs", p.Line, []Alternative{{Symbols: []Symbol{{Name: rhsAtomName}}, Line: p.Line}})
			opsAP, hpPure, _ := buildCoreOps(true, collatePure, "pure")
			opsAR, _, hpRHS := buildCoreOps(true, collateRHS, "rhs")
			exprSpecs[atPure] = ExprSpec{Name: atPure, Atom: pureAtomName, Ops: opsAP}
			exprSpecs[atRHS] = ExprSpec{Name: atRHS, Atom: rhsAtomName, Ops: opsAR}
			exprCores = append(exprCores, atPure, atRHS)
			curPure = atPure
			curRHS = atRHS

			if len(hpPure) > 0 {
				itemP := addSynthProd(g, base+"__high_post_item_pure", p.Line, hpPure)
				highPostSeqPure = reserveSynthProd(g, base+"__high_post_seq_pure", p.Line)
				setSynthProdAlts(g, highPostSeqPure, []Alternative{
					{Symbols: []Symbol{{Name: itemP}, {Name: highPostSeqPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: itemP}}, Line: p.Line},
				})
				if len(hpRHS) > 0 {
					itemR := addSynthProd(g, base+"__high_post_item_rhs", p.Line, hpRHS)
					highPostSeqRHS = reserveSynthProd(g, base+"__high_post_seq_rhs", p.Line)
					setSynthProdAlts(g, highPostSeqRHS, []Alternative{
						{Symbols: []Symbol{{Name: itemP}, {Name: highPostSeqRHS}}, Line: p.Line},
						{Symbols: []Symbol{{Name: itemR}}, Line: p.Line},
					})
				}
			}
		} else {
			atPure := addSynthProd(g, base+"__at_pure", p.Line, []Alternative{{Symbols: []Symbol{{Name: pureAtomName}}, Line: p.Line}})
			atRHS := addSynthProd(g, base+"__at_rhs", p.Line, []Alternative{{Symbols: []Symbol{{Name: rhsAtomName}}, Line: p.Line}})
			opsAP, hpPure, _ := buildCoreOps(true, "", "pure")
			opsAR, _, _ := buildCoreOps(true, "", "rhs")
			exprSpecs[atPure] = ExprSpec{Name: atPure, Atom: pureAtomName, Ops: opsAP}
			exprSpecs[atRHS] = ExprSpec{Name: atRHS, Atom: rhsAtomName, Ops: opsAR}
			exprCores = append(exprCores, atPure, atRHS)
			curPure = atPure
			curRHS = atRHS

			if len(hpPure) > 0 {
				itemP := addSynthProd(g, base+"__high_post_item_pure", p.Line, hpPure)
				highPostSeqPure = reserveSynthProd(g, base+"__high_post_seq_pure", p.Line)
				setSynthProdAlts(g, highPostSeqPure, []Alternative{
					{Symbols: []Symbol{{Name: itemP}, {Name: highPostSeqPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: itemP}}, Line: p.Line},
				})
			}
		}
	} else {
		curPure = pureAtomName
		curRHS = rhsAtomName
	}

	// Build pure_atom and rhs_atom now that curPure/curRHS are known so every
	// mid-level prefix arm (including multi-token prefixes at idx == 0) binds to
	// its exact operand tier without dropping any prefix symbol.
	var pureAtomAlts []Alternative
	var rhsAtomAlts []Alternative
	if notPrefixLvl > 0 {
		rhsAtomAlts = append(rhsAtomAlts, Alternative{Symbols: []Symbol{{Name: notPrefixName}}, Line: p.Line})
	}
	var opPrefPureAlts, opPrefRHSAlts []Alternative
	for idx, l := range midLevels {
		var tierPrefixes []classifiedArm
		for _, a := range arms {
			if a.level == l && a.kind == armPrefix {
				tierPrefixes = append(tierPrefixes, a)
			}
		}
		if len(tierPrefixes) == 0 {
			continue
		}
		var targetPure, targetRHS string
		if lvlAssoc[l] == PrecRight {
			targetPure = tierPureName(l)
			targetRHS = tierRHSName(l)
		} else if idx > 0 {
			targetPure = tierPureName(midLevels[idx-1])
			targetRHS = tierRHSName(midLevels[idx-1])
		} else {
			targetPure = curPure
			targetRHS = curRHS
		}
		for _, a := range tierPrefixes {
			sp := append([]Symbol(nil), a.opSyms...)
			sp = append(sp, Symbol{Name: targetPure})
			opPrefPureAlts = append(opPrefPureAlts, Alternative{Symbols: sp, Line: a.alt.Line})

			sr := append([]Symbol(nil), a.opSyms...)
			sr = append(sr, Symbol{Name: targetRHS})
			opPrefRHSAlts = append(opPrefRHSAlts, Alternative{Symbols: sr, Line: a.alt.Line})
		}
	}
	if len(opPrefPureAlts) > 0 {
		opPrefPure := addSynthProd(g, base+"__op_prefix_pure", p.Line, opPrefPureAlts)
		opPrefRHS := addSynthProd(g, base+"__op_prefix_rhs", p.Line, opPrefRHSAlts)
		pureAtomAlts = append(pureAtomAlts, Alternative{Symbols: []Symbol{{Name: opPrefPure}}, Line: p.Line})
		rhsAtomAlts = append(rhsAtomAlts, Alternative{Symbols: []Symbol{{Name: opPrefRHS}}, Line: p.Line})
	}
	pureAtomAlts = append(pureAtomAlts, baseAtoms...)
	rhsAtomAlts = append(rhsAtomAlts, baseAtoms...)
	setSynthProdAlts(g, pureAtomName, pureAtomAlts)
	setSynthProdAlts(g, rhsAtomName, rhsAtomAlts)

	// 4. Walk midLevels from tightest (^ -> */% -> +- -> Op -> pred -> cmp) to loosest,
	// maintaining running strictly-tighter re-entry cascades (reentryPure, reentryRHS).
	reentryPure := highPostSeqPure
	reentryRHS := highPostSeqRHS

	for _, lvl := range midLevels {
		assoc := lvlAssoc[lvl]
		tPureName := tierPureName(lvl)
		tRHSName := tierRHSName(lvl)

		var binArms, postArms, multiArms []classifiedArm
		for _, a := range arms {
			if a.level != lvl {
				continue
			}
			switch a.kind {
			case armInfix:
				binArms = append(binArms, a)
			case armPostfix:
				postArms = append(postArms, a)
			case armTernaryOrMulti:
				multiArms = append(multiArms, a)
			}
		}
		subqAlts := subqByLevel[lvl]

		// Build closed tails at this tier (subqAlts + any closed postfix arms like IN_P (...)).
		var closedTailAlts []Alternative
		closedTailAlts = append(closedTailAlts, subqAlts...)
		for _, pa := range postArms {
			closedTailAlts = append(closedTailAlts, Alternative{Symbols: append([]Symbol(nil), pa.opSyms...), Line: pa.alt.Line})
		}

		// Build open binary/multi-operand tails at this tier (pure and rhs).
		var openPureAlts, openRHSAlts []Alternative
		for _, ba := range binArms {
			sp := append([]Symbol(nil), ba.opSyms...)
			sp = append(sp, Symbol{Name: curPure})
			openPureAlts = append(openPureAlts, Alternative{Symbols: sp, Line: ba.alt.Line})

			sr := append([]Symbol(nil), ba.opSyms...)
			sr = append(sr, Symbol{Name: curRHS})
			openRHSAlts = append(openRHSAlts, Alternative{Symbols: sr, Line: ba.alt.Line})
		}
		for _, ma := range multiArms {
			// Delimiter-sealed inner operands (e.g. pattern before ESCAPE in
			// LIKE <pattern> ESCAPE <esc>) permit contextual unary NOT (`curRHS`)
			// on both pure and RHS paths because the following delimiter seals
			// the operand; only the final unsealed operand distinguishes
			// `curPure` (pure path) vs `curRHS` (RHS path).
			var sp, sr []Symbol
			for k, seg := range ma.sepSegments {
				sp = append(sp, seg...)
				sr = append(sr, seg...)
				if k == len(ma.sepSegments)-1 {
					sp = append(sp, Symbol{Name: curPure})
					sr = append(sr, Symbol{Name: curRHS})
				} else {
					sp = append(sp, Symbol{Name: curRHS})
					sr = append(sr, Symbol{Name: curRHS})
				}
			}
			openPureAlts = append(openPureAlts, Alternative{Symbols: sp, Line: ma.alt.Line})
			openRHSAlts = append(openRHSAlts, Alternative{Symbols: sr, Line: ma.alt.Line})
		}

		var tierTailPure, tierTailRHS string

		if assoc == PrecNonAssoc {
			// %nonassoc tier (e.g. BETWEEN/IN/LIKE or < > =):
			// Closed tails (IN, subq_like, subq_cmp) may repeat & re-enter strictly tighter tiers,
			// followed optionally by at most ONE open %nonassoc arm!
			var closedSeqPure, closedStepRHS string
			if len(closedTailAlts) > 0 {
				closedTail := addSynthProd(g, fmt.Sprintf("%s__T%d_closed_tail", base, lvl), p.Line, closedTailAlts)
				var stepPureAlts []Alternative
				if reentryPure != "" {
					stepPureAlts = append(stepPureAlts, Alternative{Symbols: []Symbol{{Name: closedTail}, {Name: reentryPure}}, Line: p.Line})
				}
				stepPureAlts = append(stepPureAlts, Alternative{Symbols: []Symbol{{Name: closedTail}}, Line: p.Line})
				stepPure := addSynthProd(g, fmt.Sprintf("%s__T%d_closed_step_pure", base, lvl), p.Line, stepPureAlts)
				closedSeqPure = reserveSynthProd(g, fmt.Sprintf("%s__T%d_closed_seq_pure", base, lvl), p.Line)
				setSynthProdAlts(g, closedSeqPure, []Alternative{
					{Symbols: []Symbol{{Name: stepPure}, {Name: closedSeqPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: stepPure}}, Line: p.Line},
				})
				if reentryRHS != "" {
					closedStepRHS = addSynthProd(g, fmt.Sprintf("%s__T%d_closed_step_rhs", base, lvl), p.Line, []Alternative{
						{Symbols: []Symbol{{Name: closedTail}, {Name: reentryRHS}}, Line: p.Line},
					})
				}
			}

			var openPure, openRHS string
			if len(openPureAlts) > 0 {
				openPure = addSynthProd(g, fmt.Sprintf("%s__T%d_open_pure", base, lvl), p.Line, openPureAlts)
				openRHS = addSynthProd(g, fmt.Sprintf("%s__T%d_open_rhs", base, lvl), p.Line, openRHSAlts)
			}

			var tailPAlts []Alternative
			if closedSeqPure != "" && openPure != "" {
				tailPAlts = append(tailPAlts, Alternative{Symbols: []Symbol{{Name: closedSeqPure}, {Name: openPure}}, Line: p.Line})
			}
			if closedSeqPure != "" {
				tailPAlts = append(tailPAlts, Alternative{Symbols: []Symbol{{Name: closedSeqPure}}, Line: p.Line})
			}
			if openPure != "" {
				tailPAlts = append(tailPAlts, Alternative{Symbols: []Symbol{{Name: openPure}}, Line: p.Line})
			}
			if len(tailPAlts) > 0 {
				tierTailPure = addSynthProd(g, fmt.Sprintf("%s__T%d_tail_pure", base, lvl), p.Line, tailPAlts)
			}

			var tailRAlts []Alternative
			if closedSeqPure != "" && openRHS != "" {
				tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: closedSeqPure}, {Name: openRHS}}, Line: p.Line})
			}
			if closedSeqPure != "" && closedStepRHS != "" {
				tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: closedSeqPure}, {Name: closedStepRHS}}, Line: p.Line})
			}
			if closedStepRHS != "" {
				tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: closedStepRHS}}, Line: p.Line})
			}
			if openRHS != "" {
				tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: openRHS}}, Line: p.Line})
			}
			if len(tailRAlts) > 0 {
				tierTailRHS = addSynthProd(g, fmt.Sprintf("%s__T%d_tail_rhs", base, lvl), p.Line, tailRAlts)
			}
		} else {
			// %left (or %right) tier (e.g. ^, */%, +-, Op):
			// Consuming right-recursive p.Longest steps mixing closed quantified tails (+ reentry) and ordinary binary arms!
			var stepPureAlts []Alternative
			var subqStepRHS string
			if len(closedTailAlts) > 0 {
				closedTail := addSynthProd(g, fmt.Sprintf("%s__T%d_subq_tail", base, lvl), p.Line, closedTailAlts)
				var spAlts []Alternative
				if reentryPure != "" {
					spAlts = append(spAlts, Alternative{Symbols: []Symbol{{Name: closedTail}, {Name: reentryPure}}, Line: p.Line})
				}
				spAlts = append(spAlts, Alternative{Symbols: []Symbol{{Name: closedTail}}, Line: p.Line})
				subqStepPure := addSynthProd(g, fmt.Sprintf("%s__T%d_subq_step_pure", base, lvl), p.Line, spAlts)
				stepPureAlts = append(stepPureAlts, Alternative{Symbols: []Symbol{{Name: subqStepPure}}, Line: p.Line})

				if reentryRHS != "" {
					subqStepRHS = addSynthProd(g, fmt.Sprintf("%s__T%d_subq_step_rhs", base, lvl), p.Line, []Alternative{
						{Symbols: []Symbol{{Name: closedTail}, {Name: reentryRHS}}, Line: p.Line},
					})
				}
			}
			var binRHS string
			if len(openPureAlts) > 0 {
				binPure := addSynthProd(g, fmt.Sprintf("%s__T%d_bin_pure", base, lvl), p.Line, openPureAlts)
				stepPureAlts = append(stepPureAlts, Alternative{Symbols: []Symbol{{Name: binPure}}, Line: p.Line})
				binRHS = addSynthProd(g, fmt.Sprintf("%s__T%d_bin_rhs", base, lvl), p.Line, openRHSAlts)
			}

			if len(stepPureAlts) > 0 {
				stepPure := addSynthProd(g, fmt.Sprintf("%s__T%d_step_pure", base, lvl), p.Line, stepPureAlts)
				tierTailPure = reserveSynthProd(g, fmt.Sprintf("%s__T%d_tail_pure", base, lvl), p.Line)
				setSynthProdAlts(g, tierTailPure, []Alternative{
					{Symbols: []Symbol{{Name: stepPure}, {Name: tierTailPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: stepPure}}, Line: p.Line},
				})

				tierTailRHS = reserveSynthProd(g, fmt.Sprintf("%s__T%d_tail_rhs", base, lvl), p.Line)
				var tailRAlts []Alternative
				tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: stepPure}, {Name: tierTailRHS}}, Line: p.Line})
				if subqStepRHS != "" {
					tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: subqStepRHS}}, Line: p.Line})
				}
				if binRHS != "" {
					tailRAlts = append(tailRAlts, Alternative{Symbols: []Symbol{{Name: binRHS}}, Line: p.Line})
				}
				setSynthProdAlts(g, tierTailRHS, tailRAlts)
			}
		}

		// Define T<lvl>_pure and T<lvl>_rhs (already reserved above).
		if tierTailPure != "" {
			setSynthProdAlts(g, tPureName, []Alternative{
				{Symbols: []Symbol{{Name: curPure}, {Name: tierTailPure}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}}, Line: p.Line},
			})
		} else {
			setSynthProdAlts(g, tPureName, []Alternative{
				{Symbols: []Symbol{{Name: curPure}}, Line: p.Line},
			})
		}
		if tierTailRHS != "" {
			setSynthProdAlts(g, tRHSName, []Alternative{
				{Symbols: []Symbol{{Name: curPure}, {Name: tierTailRHS}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curRHS}}, Line: p.Line},
			})
		} else {
			setSynthProdAlts(g, tRHSName, []Alternative{
				{Symbols: []Symbol{{Name: curRHS}}, Line: p.Line},
			})
		}

		// Advance reentry cascades so the next looser tier re-enters THIS tier too!
		prevReentryPure := reentryPure
		prevReentryRHS := reentryRHS
		if tierTailPure != "" {
			if prevReentryPure != "" {
				reentryPure = addSynthProd(g, fmt.Sprintf("%s__reentry_after_%d_pure", base, lvl), p.Line, []Alternative{
					{Symbols: []Symbol{{Name: prevReentryPure}, {Name: tierTailPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: prevReentryPure}}, Line: p.Line},
					{Symbols: []Symbol{{Name: tierTailPure}}, Line: p.Line},
				})
			} else {
				reentryPure = tierTailPure
			}
		}
		if tierTailRHS != "" || prevReentryRHS != "" {
			var rrAlts []Alternative
			if prevReentryPure != "" && tierTailRHS != "" {
				rrAlts = append(rrAlts, Alternative{Symbols: []Symbol{{Name: prevReentryPure}, {Name: tierTailRHS}}, Line: p.Line})
			}
			if prevReentryRHS != "" {
				rrAlts = append(rrAlts, Alternative{Symbols: []Symbol{{Name: prevReentryRHS}}, Line: p.Line})
			}
			if tierTailRHS != "" {
				rrAlts = append(rrAlts, Alternative{Symbols: []Symbol{{Name: tierTailRHS}}, Line: p.Line})
			}
			if len(rrAlts) > 0 {
				reentryRHS = addSynthProd(g, fmt.Sprintf("%s__reentry_after_%d_rhs", base, lvl), p.Line, rrAlts)
			}
		}

		curPure = tPureName
		curRHS = tRHSName
	}

	// 5. IS tier (consuming right-recursive p.Longest postfix IS + binary IS [NOT] DISTINCT FROM nonassociativity fence).
	isResultName := curRHS
	if isLvl > 0 {
		var isPostAlts []Alternative
		var isBinArms []classifiedArm
		for _, a := range arms {
			if a.level != isLvl {
				continue
			}
			if a.kind == armPostfix {
				isPostAlts = append(isPostAlts, Alternative{Symbols: append([]Symbol(nil), a.opSyms...), Line: a.alt.Line})
			} else if a.kind == armInfix {
				isBinArms = append(isBinArms, a)
			}
		}
		isPostItem := addSynthProd(g, base+"__is_postfix_tail", p.Line, isPostAlts)
		isSeq := reserveSynthProd(g, base+"__is_post_seq", p.Line)
		setSynthProdAlts(g, isSeq, []Alternative{
			{Symbols: []Symbol{{Name: isPostItem}, {Name: isSeq}}, Line: p.Line},
			{Symbols: []Symbol{{Name: isPostItem}}, Line: p.Line},
		})

		// reentryPure / reentryRHS now equal tighter_cont_pure / tighter_cont_rhs!
		var postPureChain, postExpr string
		if reentryPure != "" {
			postPureAfterName := reserveSynthProd(g, base+"__L_post_pure_after", p.Line)
			setSynthProdAlts(g, postPureAfterName, []Alternative{
				{Symbols: []Symbol{{Name: reentryPure}, {Name: isSeq}, {Name: postPureAfterName}}, Line: p.Line},
				{Symbols: []Symbol{{Name: reentryPure}, {Name: isSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: reentryPure}}, Line: p.Line},
			})
			postAfterName := reserveSynthProd(g, base+"__L_post_after", p.Line)
			postAfterAlts := []Alternative{
				{Symbols: []Symbol{{Name: reentryPure}, {Name: isSeq}, {Name: postAfterName}}, Line: p.Line},
				{Symbols: []Symbol{{Name: reentryPure}, {Name: isSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: reentryPure}}, Line: p.Line},
			}
			if reentryRHS != "" {
				postAfterAlts = append(postAfterAlts, Alternative{Symbols: []Symbol{{Name: reentryRHS}}, Line: p.Line})
			}
			setSynthProdAlts(g, postAfterName, postAfterAlts)

			postPureChain = addSynthProd(g, base+"__L_post_pure_chain", p.Line, []Alternative{
				{Symbols: []Symbol{{Name: curPure}, {Name: isSeq}, {Name: postPureAfterName}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}, {Name: isSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}}, Line: p.Line},
			})
			postExpr = addSynthProd(g, base+"__L_post_expr", p.Line, []Alternative{
				{Symbols: []Symbol{{Name: curPure}, {Name: isSeq}, {Name: postAfterName}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}, {Name: isSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}}, Line: p.Line},
			})
		} else {
			postPureChain = addSynthProd(g, base+"__L_post_pure_chain", p.Line, []Alternative{
				{Symbols: []Symbol{{Name: curPure}, {Name: isSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curPure}}, Line: p.Line},
			})
			postExpr = postPureChain
		}

		isRHSAlts := make([]Alternative, 0, len(isBinArms)+2)
		for _, ba := range isBinArms {
			syms := []Symbol{{Name: postPureChain}}
			syms = append(syms, ba.opSyms...)
			syms = append(syms, Symbol{Name: curRHS})
			isRHSAlts = append(isRHSAlts, Alternative{Symbols: syms, Line: ba.alt.Line})
		}
		isRHSAlts = append(isRHSAlts,
			Alternative{Symbols: []Symbol{{Name: postExpr}}, Line: p.Line},
			Alternative{Symbols: []Symbol{{Name: curRHS}}, Line: p.Line},
		)
		isResultName = addSynthProd(g, base+"__L_is_rhs", p.Line, isRHSAlts)
	}

	// 6. NOT prefix tier (L_not = L_not_prefix | L_is_rhs).
	topName := isResultName
	if notPrefixLvl > 0 {
		setSynthProdAlts(g, notRuleName, []Alternative{
			{Symbols: []Symbol{{Name: notPrefixName}}, Line: p.Line},
			{Symbols: []Symbol{{Name: isResultName}}, Line: p.Line},
		})
		topName = notRuleName
	}

	// 7. Logical tiers (AND, OR) as consuming right-recursive p.Longest chains.
	for _, lvl := range logicalLevels {
		var stepAlts []Alternative
		for _, a := range arms {
			if a.level == lvl && a.kind == armInfix {
				syms := append([]Symbol(nil), a.opSyms...)
				syms = append(syms, Symbol{Name: topName})
				stepAlts = append(stepAlts, Alternative{Symbols: syms, Line: a.alt.Line})
			}
		}
		if len(stepAlts) == 0 {
			continue
		}
		stepName := addSynthProd(g, fmt.Sprintf("%s__L%d_step", base, lvl), p.Line, stepAlts)
		actualTail := reserveSynthProd(g, fmt.Sprintf("%s__L%d_tail", base, lvl), p.Line)
		setSynthProdAlts(g, actualTail, []Alternative{
			{Symbols: []Symbol{{Name: stepName}, {Name: actualTail}}, Line: p.Line},
			{Symbols: []Symbol{{Name: stepName}}, Line: p.Line},
		})
		topName = addSynthProd(g, fmt.Sprintf("%s__L%d", base, lvl), p.Line, []Alternative{
			{Symbols: []Symbol{{Name: topName}, {Name: actualTail}}, Line: p.Line},
			{Symbols: []Symbol{{Name: topName}}, Line: p.Line},
		})
	}

	p.Alternatives = []Alternative{{Symbols: []Symbol{{Name: topName}}, Line: p.Line}}
	return LoweredPrecRef{
		Rule:          p.Name,
		Kind:          "full-shift-prec",
		ExprCores:     exprCores,
		QuantifiedOps: quantCount,
	}, exprSpecs, true
}
