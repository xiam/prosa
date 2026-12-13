package yaccimport

import (
	"fmt"
)

// Prosa `expr` declaration.
func lowerSimpleExpr(g *Grammar, p *Production, arms []classifiedArm) (LoweredPrecRef, map[string]ExprSpec, bool) {
	for _, arm := range arms {
		if arm.kind == armPrefix && arm.assoc == PrecNonAssoc {
			for _, other := range arms {
				if other.kind != armAtom && other.kind != armPrefix && other.level == arm.level {
					return LoweredPrecRef{}, nil, false
				}
			}
		}
	}
	var atomAlts []Alternative
	var ops []ExprOpSpec
	for i, arm := range arms {
		switch arm.kind {
		case armAtom:
			atomAlts = append(atomAlts, arm.alt)
		case armPrefix:
			op := arm.opSyms[0]
			ops = append(ops, ExprOpSpec{
				Form:  "prefix",
				Power: prefixPower(arm),
				Token: op,
				Kind:  opKindName(p.Name, "Prefix", i),
			})
		case armInfix:
			op := arm.opSyms[0]
			ops = append(ops, ExprOpSpec{
				Form:  "infix",
				Assoc: string(arm.assoc),
				Power: arm.level * 10,
				Token: op,
				Kind:  opKindName(p.Name, "Infix", i),
			})
		case armPostfix:
			op := arm.opSyms[0]
			var tails [][]Symbol
			if len(arm.opSyms) > 1 {
				tails = [][]Symbol{arm.opSyms[1:]}
			}
			ops = append(ops, ExprOpSpec{
				Form:     "postfix",
				Power:    arm.level * 10,
				Token:    op,
				Kind:     opKindName(p.Name, "Postfix", i),
				TailAlts: tails,
			})
		}
	}
	atomName := addSynthProd(g, p.Name+"__atom", p.Line, atomAlts)
	spec := ExprSpec{
		Name: p.Name,
		Atom: atomName,
		Ops:  ops,
	}
	// Keep production stub referencing atom so closure includes atomName.
	p.Alternatives = []Alternative{{Symbols: []Symbol{{Name: atomName}}, Line: p.Line}}
	return LoweredPrecRef{
		Rule:      p.Name,
		Kind:      "simple-expr",
		ExprCores: []string{p.Name},
	}, map[string]ExprSpec{p.Name: spec}, true
}

// lowerRestrictedExpr lowers restricted b_expr-style grammars (e.g. PG18 b_expr):
//   - Independent from a_expr; zero NOT/NOT_LA entry.
//   - Tightest single-token arithmetic/cast/unary tiers in one Prosa `expr` core (b_add),
//     fed by atom = low-precedence generic prefix (qual_Op b_add) | c_expr.
//   - Multi-token %left Op tier (b_op) handling OPERATOR(schema.op).
//   - %nonassoc comparison tier (b_cmp).
//   - %nonassoc IS postfix (IS [NOT] DOCUMENT) with right-recursive re-entry + binary IS [NOT] DISTINCT FROM.
func lowerRestrictedExpr(g *Grammar, p *Production, arms []classifiedArm, levels []int, lvlAssoc map[int]PrecAssoc, _ bool) (LoweredPrecRef, map[string]ExprSpec, bool) {
	// Reject any arm shapes not handled by restricted-expr lowering before mutating g.
	for _, a := range arms {
		if a.kind == armTernaryOrMulti || a.kind == armSubqPostfix {
			return LoweredPrecRef{}, nil, false
		}
	}

	// Partition tiers into:
	//  - tightSingleLevels: consecutive highest levels whose infix/prefix/postfix ops are all single-token
	//    (and not %nonassoc).
	//  - lowerLevels: remaining levels below tightSingleLevels (e.g. %left Op with qual_Op, %nonassoc cmp, %nonassoc IS).
	tightStart := len(levels)
	for i := len(levels) - 1; i >= 0; i-- {
		lvl := levels[i]
		if lvlAssoc[lvl] == PrecNonAssoc {
			break
		}
		allSingle := true
		for _, a := range arms {
			if a.kind == armAtom || a.level != lvl {
				continue
			}
			if a.kind == armPrefix || a.kind == armInfix {
				if len(a.opSyms) != 1 || !isSingleTokenSymbol(g, a.opSyms[0]) {
					allSingle = false
					break
				}
			} else if a.kind == armPostfix {
				if len(a.opSyms) == 0 || !isSingleTokenSymbol(g, a.opSyms[0]) {
					allSingle = false
					break
				}
			}
		}
		if !allSingle {
			break
		}
		tightStart = i
	}
	tightSet := map[int]bool{}
	for i := tightStart; i < len(levels); i++ {
		tightSet[levels[i]] = true
	}

	var baseAtomAlts []Alternative
	var lowPrefixArms []classifiedArm
	var tightOps []ExprOpSpec
	for i, arm := range arms {
		if arm.kind == armAtom {
			baseAtomAlts = append(baseAtomAlts, arm.alt)
			continue
		}
		if tightSet[arm.level] {
			switch arm.kind {
			case armPrefix:
				op := arm.opSyms[0]
				tightOps = append(tightOps, ExprOpSpec{
					Form:  "prefix",
					Power: prefixPower(arm),
					Token: op,
					Kind:  opKindName(p.Name, "Prefix", i),
				})
			case armInfix:
				op := arm.opSyms[0]
				tightOps = append(tightOps, ExprOpSpec{
					Form:  "infix",
					Assoc: string(arm.assoc),
					Power: arm.level * 10,
					Token: op,
					Kind:  opKindName(p.Name, "Infix", i),
				})
			case armPostfix:
				op := arm.opSyms[0]
				var tails [][]Symbol
				if len(arm.opSyms) > 1 {
					tails = [][]Symbol{arm.opSyms[1:]}
				}
				tightOps = append(tightOps, ExprOpSpec{
					Form:     "postfix",
					Power:    arm.level * 10,
					Token:    op,
					Kind:     opKindName(p.Name, "Postfix", i),
					TailAlts: tails,
				})
			}
			continue
		}
		if arm.kind == armPrefix {
			// Lower-tier prefix arms bind to addCoreName, which is strictly tighter
			// only when they sit at the tightest lower level (levels[tightStart-1])
			// and do not require %right self-chaining with same-tier non-prefix ops.
			if tightStart == 0 || arm.level != levels[tightStart-1] {
				return LoweredPrecRef{}, nil, false
			}
			if lvlAssoc[arm.level] == PrecRight || lvlAssoc[arm.level] == PrecNonAssoc {
				for _, other := range arms {
					if other.level == arm.level && other.kind != armPrefix && other.kind != armAtom {
						return LoweredPrecRef{}, nil, false
					}
				}
			}
			lowPrefixArms = append(lowPrefixArms, arm)
		}
	}

	// Build atom and tight Prosa expr core.
	atomName := reserveSynthProd(g, p.Name+"__atom", p.Line)
	addCoreName := atomName
	if len(tightOps) > 0 {
		addCoreName = reserveSynthProd(g, p.Name+"__core", p.Line)
	}
	atomAlts := make([]Alternative, 0, len(baseAtomAlts)+len(lowPrefixArms))
	if len(lowPrefixArms) > 0 {
		prefAlts := make([]Alternative, 0, len(lowPrefixArms))
		for _, pa := range lowPrefixArms {
			syms := append([]Symbol(nil), pa.opSyms...)
			syms = append(syms, Symbol{Name: addCoreName})
			prefAlts = append(prefAlts, Alternative{Symbols: syms, Line: pa.alt.Line})
		}
		prefName := addSynthProd(g, p.Name+"__op_prefix", p.Line, prefAlts)
		atomAlts = append(atomAlts, Alternative{Symbols: []Symbol{{Name: prefName}}, Line: p.Line})
	}
	atomAlts = append(atomAlts, baseAtomAlts...)
	setSynthProdAlts(g, atomName, atomAlts)

	exprSpecs := map[string]ExprSpec{}
	var exprCores []string
	var curName string
	if len(tightOps) > 0 {
		setSynthProdAlts(g, addCoreName, []Alternative{{Symbols: []Symbol{{Name: atomName}}, Line: p.Line}})
		exprSpecs[addCoreName] = ExprSpec{
			Name: addCoreName,
			Atom: atomName,
			Ops:  tightOps,
		}
		exprCores = append(exprCores, addCoreName)
		curName = addCoreName
	} else {
		curName = atomName
	}

	// Also build high_post_seq for postfix re-entry if tightOps had postfix ops (e.g. TYPECAST).
	var tightPostAlts []Alternative
	for _, a := range arms {
		if tightSet[a.level] && a.kind == armPostfix {
			tightPostAlts = append(tightPostAlts, Alternative{Symbols: append([]Symbol(nil), a.opSyms...), Line: a.alt.Line})
		}
	}
	var tighterContRules []string
	if len(tightPostAlts) > 0 {
		itemName := addSynthProd(g, p.Name+"__post_item", p.Line, tightPostAlts)
		actualSeq := reserveSynthProd(g, p.Name+"__post_seq", p.Line)
		setSynthProdAlts(g, actualSeq, []Alternative{
			{Symbols: []Symbol{{Name: itemName}, {Name: actualSeq}}, Line: p.Line},
			{Symbols: []Symbol{{Name: itemName}}, Line: p.Line},
		})
		tighterContRules = append(tighterContRules, actualSeq)
	}
	// Also build precedence-cut tight arithmetic tail continuations for lower-tier
	// postfix re-entry (e.g. `0 IS DOCUMENT * 2 + 3` cuts `*` RHS strictly
	// above `*`, so `* 2` binds before `+ 3`).
	hasLowerPost := false
	for i := 0; i < tightStart; i++ {
		for _, a := range arms {
			if a.level == levels[i] && a.kind == armPostfix {
				hasLowerPost = true
				break
			}
		}
	}
	if hasLowerPost {
		for i := len(levels) - 1; i >= tightStart; i-- {
			lvl := levels[i]
			var stepAlts []Alternative
			for _, a := range arms {
				if a.level == lvl && a.kind == armInfix {
					stepAlts = append(stepAlts, a.alt)
				}
			}
			if len(stepAlts) == 0 {
				continue
			}
			var cutOps []ExprOpSpec
			for _, op := range tightOps {
				if op.Power > lvl*10 || (lvlAssoc[lvl] == PrecRight && op.Power == lvl*10) {
					cutOps = append(cutOps, op)
				}
			}
			rhsTarget := atomName
			if len(cutOps) > 0 {
				cutName := addSynthProd(g, fmt.Sprintf("%s__cut_%d", p.Name, lvl), p.Line, []Alternative{{Symbols: []Symbol{{Name: atomName}}, Line: p.Line}})
				exprSpecs[cutName] = ExprSpec{
					Name: cutName,
					Atom: atomName,
					Ops:  cutOps,
				}
				exprCores = append(exprCores, cutName)
				rhsTarget = cutName
			}
			var builtSteps []Alternative
			for _, a := range arms {
				if a.level == lvl && a.kind == armInfix {
					syms := append([]Symbol(nil), a.opSyms...)
					syms = append(syms, Symbol{Name: rhsTarget})
					builtSteps = append(builtSteps, Alternative{Symbols: syms, Line: a.alt.Line})
				}
			}
			st := addSynthProd(g, fmt.Sprintf("%s__t%d_step", p.Name, lvl), p.Line, builtSteps)
			if lvlAssoc[lvl] == PrecRight {
				tighterContRules = append(tighterContRules, st)
			} else {
				actualTl := reserveSynthProd(g, fmt.Sprintf("%s__t%d_tail", p.Name, lvl), p.Line)
				setSynthProdAlts(g, actualTl, []Alternative{
					{Symbols: []Symbol{{Name: st}, {Name: actualTl}}, Line: p.Line},
					{Symbols: []Symbol{{Name: st}}, Line: p.Line},
				})
				tighterContRules = append(tighterContRules, actualTl)
			}
		}
	}

	// Walk lowerLevels from tightest to loosest.
	for i := tightStart - 1; i >= 0; i-- {
		lvl := levels[i]
		assoc := lvlAssoc[lvl]
		var infixArms, postArms []classifiedArm
		for _, a := range arms {
			if a.level != lvl {
				continue
			}
			switch a.kind {
			case armInfix:
				infixArms = append(infixArms, a)
			case armPostfix:
				postArms = append(postArms, a)
			}
		}

		if len(postArms) > 0 {
			// Postfix arms at this lower tier (e.g. %nonassoc IS [NOT] DOCUMENT or
			// %left/%right postfix operators), with re-entry into strictly tighter
			// continuations and optional same-level infix arms.
			pItemAlts := make([]Alternative, 0, len(postArms))
			for _, pa := range postArms {
				pItemAlts = append(pItemAlts, Alternative{Symbols: append([]Symbol(nil), pa.opSyms...), Line: pa.alt.Line})
			}
			pItem := addSynthProd(g, fmt.Sprintf("%s__is_post_%d", p.Name, lvl), p.Line, pItemAlts)
			pSeq := reserveSynthProd(g, fmt.Sprintf("%s__is_post_seq_%d", p.Name, lvl), p.Line)
			setSynthProdAlts(g, pSeq, []Alternative{
				{Symbols: []Symbol{{Name: pItem}, {Name: pSeq}}, Line: p.Line},
				{Symbols: []Symbol{{Name: pItem}}, Line: p.Line},
			})

			// Build re-entry cascade from tighterContRules (if any).
			var postChain string
			if len(tighterContRules) > 0 {
				contName := buildCascade(g, fmt.Sprintf("%s__cont_%d", p.Name, lvl), p.Line, tighterContRules)
				after := reserveSynthProd(g, fmt.Sprintf("%s__post_after_%d", p.Name, lvl), p.Line)
				setSynthProdAlts(g, after, []Alternative{
					{Symbols: []Symbol{{Name: contName}, {Name: pSeq}, {Name: after}}, Line: p.Line},
					{Symbols: []Symbol{{Name: contName}, {Name: pSeq}}, Line: p.Line},
					{Symbols: []Symbol{{Name: contName}}, Line: p.Line},
				})
				postChain = addSynthProd(g, fmt.Sprintf("%s__post_chain_%d", p.Name, lvl), p.Line, []Alternative{
					{Symbols: []Symbol{{Name: curName}, {Name: pSeq}, {Name: after}}, Line: p.Line},
					{Symbols: []Symbol{{Name: curName}, {Name: pSeq}}, Line: p.Line},
					{Symbols: []Symbol{{Name: curName}}, Line: p.Line},
				})
			} else {
				postChain = addSynthProd(g, fmt.Sprintf("%s__post_chain_%d", p.Name, lvl), p.Line, []Alternative{
					{Symbols: []Symbol{{Name: curName}, {Name: pSeq}}, Line: p.Line},
					{Symbols: []Symbol{{Name: curName}}, Line: p.Line},
				})
			}

			if len(infixArms) > 0 {
				if assoc == PrecNonAssoc {
					tierAlts := make([]Alternative, 0, len(infixArms)+1)
					infixTailAlts := make([]Alternative, 0, len(infixArms))
					for _, ia := range infixArms {
						ts := append([]Symbol(nil), ia.opSyms...)
						ts = append(ts, Symbol{Name: curName})
						infixTailAlts = append(infixTailAlts, Alternative{Symbols: ts, Line: ia.alt.Line})
						syms := []Symbol{{Name: postChain}}
						syms = append(syms, ts...)
						tierAlts = append(tierAlts, Alternative{Symbols: syms, Line: ia.alt.Line})
					}
					tierAlts = append(tierAlts, Alternative{Symbols: []Symbol{{Name: postChain}}, Line: p.Line})
					curName = addSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line, tierAlts)
					infixTail := addSynthProd(g, fmt.Sprintf("%s__tier_%d_infix_tail", p.Name, lvl), p.Line, infixTailAlts)
					mixedCont := addSynthProd(g, fmt.Sprintf("%s__tier_%d_cont", p.Name, lvl), p.Line, []Alternative{
						{Symbols: []Symbol{{Name: pSeq}, {Name: infixTail}}, Line: p.Line},
						{Symbols: []Symbol{{Name: pSeq}}, Line: p.Line},
						{Symbols: []Symbol{{Name: infixTail}}, Line: p.Line},
					})
					tighterContRules = append(tighterContRules, mixedCont)
				} else if assoc == PrecRight {
					tierName := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line)
					tierAlts := make([]Alternative, 0, len(infixArms)+1)
					contAlts := make([]Alternative, 0, 2*len(infixArms)+1)
					for _, ia := range infixArms {
						cs := append([]Symbol(nil), ia.opSyms...)
						cs = append(cs, Symbol{Name: tierName})
						contAlts = append(contAlts, Alternative{Symbols: append([]Symbol{{Name: pSeq}}, cs...), Line: ia.alt.Line})
						contAlts = append(contAlts, Alternative{Symbols: cs, Line: ia.alt.Line})
						syms := []Symbol{{Name: postChain}}
						syms = append(syms, cs...)
						tierAlts = append(tierAlts, Alternative{Symbols: syms, Line: ia.alt.Line})
					}
					contAlts = append(contAlts, Alternative{Symbols: []Symbol{{Name: pSeq}}, Line: p.Line})
					tierAlts = append(tierAlts, Alternative{Symbols: []Symbol{{Name: postChain}}, Line: p.Line})
					setSynthProdAlts(g, tierName, tierAlts)
					mixedCont := addSynthProd(g, fmt.Sprintf("%s__tier_%d_cont", p.Name, lvl), p.Line, contAlts)
					tighterContRules = append(tighterContRules, mixedCont)
					curName = tierName
				} else {
					// %left mixed postfix + infix tier: both postfix steps and infix
					// steps (with strictly tighter curName RHS) chain uniformly from
					// curName, so a same-tier postfix after a left-associative infix
					// extends the completed infix expression rather than binding into
					// its RHS.
					stepAlts := make([]Alternative, 0, 2*len(postArms)+len(infixArms))
					var contName string
					if len(tighterContRules) > 0 {
						contName = buildCascade(g, fmt.Sprintf("%s__cont_%d", p.Name, lvl), p.Line, tighterContRules)
					}
					for _, pa := range postArms {
						if contName != "" {
							syms := append([]Symbol(nil), pa.opSyms...)
							syms = append(syms, Symbol{Name: contName})
							stepAlts = append(stepAlts, Alternative{Symbols: syms, Line: pa.alt.Line})
						}
						stepAlts = append(stepAlts, Alternative{Symbols: append([]Symbol(nil), pa.opSyms...), Line: pa.alt.Line})
					}
					for _, ia := range infixArms {
						syms := append([]Symbol(nil), ia.opSyms...)
						syms = append(syms, Symbol{Name: curName})
						stepAlts = append(stepAlts, Alternative{Symbols: syms, Line: ia.alt.Line})
					}
					stepName := addSynthProd(g, fmt.Sprintf("%s__tier_%d_step", p.Name, lvl), p.Line, stepAlts)
					actualTail := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d_tail", p.Name, lvl), p.Line)
					setSynthProdAlts(g, actualTail, []Alternative{
						{Symbols: []Symbol{{Name: stepName}, {Name: actualTail}}, Line: p.Line},
						{Symbols: []Symbol{{Name: stepName}}, Line: p.Line},
					})
					tighterContRules = append(tighterContRules, actualTail)
					curName = addSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line, []Alternative{
						{Symbols: []Symbol{{Name: curName}, {Name: actualTail}}, Line: p.Line},
						{Symbols: []Symbol{{Name: curName}}, Line: p.Line},
					})
				}
			} else {
				tighterContRules = append(tighterContRules, pSeq)
				curName = postChain
			}
			continue
		}

		if len(infixArms) == 0 {
			continue
		}

		if assoc == PrecNonAssoc {
			tailAlts := make([]Alternative, 0, len(infixArms))
			for _, ia := range infixArms {
				syms := append([]Symbol(nil), ia.opSyms...)
				syms = append(syms, Symbol{Name: curName})
				tailAlts = append(tailAlts, Alternative{Symbols: syms, Line: ia.alt.Line})
			}
			tailName := addSynthProd(g, fmt.Sprintf("%s__tier_%d_tail", p.Name, lvl), p.Line, tailAlts)
			tighterContRules = append(tighterContRules, tailName)
			curName = addSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line, []Alternative{
				{Symbols: []Symbol{{Name: curName}, {Name: tailName}}, Line: p.Line},
				{Symbols: []Symbol{{Name: curName}}, Line: p.Line},
			})
			continue
		}

		if assoc == PrecRight {
			tierName := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line)
			contAlts := make([]Alternative, 0, len(infixArms))
			tierAlts := make([]Alternative, 0, len(infixArms)+1)
			for _, ia := range infixArms {
				cs := append([]Symbol(nil), ia.opSyms...)
				cs = append(cs, Symbol{Name: tierName})
				contAlts = append(contAlts, Alternative{Symbols: cs, Line: ia.alt.Line})
				ts := []Symbol{{Name: curName}}
				ts = append(ts, cs...)
				tierAlts = append(tierAlts, Alternative{Symbols: ts, Line: ia.alt.Line})
			}
			tierAlts = append(tierAlts, Alternative{Symbols: []Symbol{{Name: curName}}, Line: p.Line})
			setSynthProdAlts(g, tierName, tierAlts)
			contName := addSynthProd(g, fmt.Sprintf("%s__tier_%d_tail", p.Name, lvl), p.Line, contAlts)
			tighterContRules = append(tighterContRules, contName)
			curName = tierName
			continue
		}

		// %left multi-token infix (e.g. qual_Op).
		stepAlts := make([]Alternative, 0, len(infixArms))
		for _, ia := range infixArms {
			syms := append([]Symbol(nil), ia.opSyms...)
			syms = append(syms, Symbol{Name: curName})
			stepAlts = append(stepAlts, Alternative{Symbols: syms, Line: ia.alt.Line})
		}
		stepName := addSynthProd(g, fmt.Sprintf("%s__tier_%d_step", p.Name, lvl), p.Line, stepAlts)
		actualTail := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d_tail", p.Name, lvl), p.Line)
		setSynthProdAlts(g, actualTail, []Alternative{
			{Symbols: []Symbol{{Name: stepName}, {Name: actualTail}}, Line: p.Line},
			{Symbols: []Symbol{{Name: stepName}}, Line: p.Line},
		})
		tighterContRules = append(tighterContRules, actualTail)
		curName = addSynthProd(g, fmt.Sprintf("%s__tier_%d", p.Name, lvl), p.Line, []Alternative{
			{Symbols: []Symbol{{Name: curName}, {Name: actualTail}}, Line: p.Line},
			{Symbols: []Symbol{{Name: curName}}, Line: p.Line},
		})
	}

	p.Alternatives = []Alternative{{Symbols: []Symbol{{Name: curName}}, Line: p.Line}}
	return LoweredPrecRef{
		Rule:      p.Name,
		Kind:      "restricted-expr",
		ExprCores: exprCores,
	}, exprSpecs, true
}
