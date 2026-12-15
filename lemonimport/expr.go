package lemonimport

import (
	"fmt"
	"sort"
	"strings"
)

// LoweredPrecRef records an operator-precedence rule lowered to Prosa `expr`.
type LoweredPrecRef struct {
	Rule      string   `json:"rule"`
	Kind      string   `json:"kind"`
	ExprCores []string `json:"exprCores"`
}

// ExprOpSpec describes one operator entry inside a Prosa `expr` declaration.
type ExprOpSpec struct {
	Form     string        // "prefix", "infix", or "postfix"
	Assoc    string        // "left", "right", "nonassoc" (infix only)
	Power    int           // positive Prosa binding power
	Token    string        // terminal token name (optional FB union handled via cloned ops)
	Kind     string        // Prosa operator node kind
	TailAlts [][]RHSSymbol // optional alternatives for postfix tail
}

// ExprSpec describes a generated Prosa `expr` declaration.
type ExprSpec struct {
	Name  string
	Owner string
	Atom  string
	Ops   []ExprOpSpec
}

type exprArmKind int

const (
	armAtom exprArmKind = iota
	armPrefix
	armInfix
	armPostfix
)

type classifiedExprArm struct {
	kind     exprArmKind
	alt      Alternative
	opSyms   []RHSSymbol // prefix: leading syms before trailing expr; infix: middle between expr..expr; postfix: after leading expr
	redLvl   int
	redAssoc PrecAssoc
	precPos  Pos
}

type exprExpandedInfix struct {
	leadTok    string
	shiftLvl   int
	shiftAssoc PrecAssoc
	redLvl     int
	redAssoc   PrecAssoc
	tailMid    []RHSSymbol // symbols strictly between leadTok and trailing expr
	pos        Pos
}

type exprExpandedPostfix struct {
	leadTok  string
	shiftLvl int
	tailSyms []RHSSymbol
	pos      Pos
}

type exprExpandedPrefix struct {
	prefixSyms []RHSSymbol // excludes trailing expr; len==1 single-token, len>1 multi-token
	leadToks   []string    // expanded members when len(prefixSyms)==1
	redLvl     int
	redAssoc   PrecAssoc
	pos        Pos
}

type exprCutKey struct {
	lvl   int
	assoc PrecAssoc
}

func isSingleExprSelf(sym RHSSymbol, name string) bool {
	return len(sym.Members) == 0 && sym.Name == name
}

func altContainsRule(alt Alternative, name string) bool {
	for _, s := range alt.Symbols {
		if len(s.Members) == 0 && s.Name == name {
			return true
		}
	}
	return false
}

func classifyLemonExprArms(p *Production, g *Grammar, pl precLookup) ([]classifiedExprArm, bool) {
	if len(p.Alternatives) < 2 {
		return nil, false
	}
	var arms []classifiedExprArm
	atomCount := 0
	leftRecCount := 0
	hasPrec := false
	for _, alt := range p.Alternatives {
		if len(alt.Symbols) == 0 {
			// Empty/epsilon expression rule is outside Prosa atom/expr lowering.
			return nil, false
		}
		startsSelf := isSingleExprSelf(alt.Symbols[0], p.Name)
		endsSelf := isSingleExprSelf(alt.Symbols[len(alt.Symbols)-1], p.Name)
		rLvl, rAssoc, _, rPos := lemonRulePrec(g, pl, alt)
		if (startsSelf || endsSelf) && rLvl > 0 {
			hasPrec = true
		}
		if (startsSelf || endsSelf) && !hasPrec {
			for _, s := range alt.Symbols {
				if mems, isTerm := expandTerminalMembers(g, s); isTerm {
					for _, m := range mems {
						if l, _, ok := pl.tokenPrec(m); ok && l > 0 {
							hasPrec = true
							break
						}
					}
				}
				if hasPrec {
					break
				}
			}
		}

		switch {
		case !startsSelf && !endsSelf:
			if altContainsRule(alt, p.Name) {
				// Indirect self inside atom (like LPAREN expr RPAREN) is allowed if consuming,
				// which gogen recursion validator checks cleanly.
			}
			arms = append(arms, classifiedExprArm{
				kind: armAtom,
				alt:  alt,
			})
			atomCount++

		case !startsSelf && endsSelf:
			if len(alt.Symbols) < 2 {
				return nil, false
			}
			// Reject bare self-reference or prefixes containing embedded unparenthesized self.
			prefixPart := alt.Symbols[:len(alt.Symbols)-1]
			for _, s := range prefixPart {
				if isSingleExprSelf(s, p.Name) {
					return nil, false
				}
			}
			arms = append(arms, classifiedExprArm{
				kind:     armPrefix,
				alt:      alt,
				opSyms:   prefixPart,
				redLvl:   rLvl,
				redAssoc: rAssoc,
				precPos:  rPos,
			})

		case startsSelf && endsSelf:
			if len(alt.Symbols) < 3 {
				return nil, false
			}
			mid := alt.Symbols[1 : len(alt.Symbols)-1]
			arms = append(arms, classifiedExprArm{
				kind:     armInfix,
				alt:      alt,
				opSyms:   mid,
				redLvl:   rLvl,
				redAssoc: rAssoc,
				precPos:  rPos,
			})
			leftRecCount++

		case startsSelf && !endsSelf:
			if len(alt.Symbols) < 2 {
				return nil, false
			}
			arms = append(arms, classifiedExprArm{
				kind:     armPostfix,
				alt:      alt,
				opSyms:   alt.Symbols[1:],
				redLvl:   rLvl,
				redAssoc: rAssoc,
				precPos:  rPos,
			})
			leftRecCount++
		}
	}
	if atomCount == 0 || leftRecCount == 0 || !hasPrec {
		return nil, false
	}
	return arms, true
}

// expandTerminalMembers expands a terminal, %token_class, or inline A|B symbol
// into ordered member terminal names (non-empty) or returns false if not purely terminal.
func expandTerminalMembers(g *Grammar, sym RHSSymbol) ([]string, bool) {
	if len(sym.Members) > 0 {
		return sym.Members, true
	}
	if g.ByName[sym.Name] != nil {
		return nil, false
	}
	if tc := g.ClassByName[sym.Name]; tc != nil {
		return tc.Members, true
	}
	return []string{sym.Name}, true
}

func uniqueTokensInOrder(items []string) []string {
	seen := make(map[string]bool, len(items))
	var out []string
	for _, s := range items {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func sanitizeBase(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else if i == 0 && c >= '0' && c <= '9' {
			b.WriteByte('_')
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "_"
	}
	return b.String()
}

func opKindName(ruleName, role string, idx int) string {
	return fmt.Sprintf("%s_%s_%d", sanitizeBase(ruleName), role, idx)
}

func addSynthProd(g *Grammar, base string, line int, alts []Alternative) string {
	name := base
	for idx := 2; g.ByName[name] != nil; idx++ {
		name = fmt.Sprintf("%s_%d", base, idx)
	}
	p := &Production{Name: name, Line: line, Alternatives: alts}
	g.Productions = append(g.Productions, p)
	g.ByName[name] = p
	return name
}

func reserveSynthProd(g *Grammar, base string, line int) string {
	return addSynthProd(g, base, line, nil)
}

// lowerLemonExprRules detects left-recursive operator-precedence rules and
// lowers them into Prosa `expr` declarations, faithfully preserving Lemon's
// FindRulePrecedences (leftmost RHS terminal or [TOKEN]), %token_class /
// multiterminal split shift-vs-reduce precedences, multi-token infix tails,
// %nonassoc blocking, and uniform %fallback expansion.
//
// Any precedence, conflict, or fallback combination on a candidate expression
// rule that cannot be faithfully preserved fails closed with a SourceError.
func lowerLemonExprRules(
	g *Grammar,
	roots []string,
	skipSet map[string]bool,
	lrByRoot map[string]*lrModel,
) (*Grammar, map[string]ExprSpec, []LoweredPrecRef, error) {
	pl := buildPrecLookup(g)
	work := cloneGrammar(g)
	reach, _ := computeClosureOrdered(work, roots)

	exprSpecs := make(map[string]ExprSpec)
	var loweredRefs []LoweredPrecRef

	for _, p := range reach {
		if skipSet[p.Name] {
			continue
		}
		arms, ok := classifyLemonExprArms(p, work, pl)
		if !ok {
			continue
		}
		ref, specs, err := lowerOneLemonExpr(work, pl, p, arms, roots, lrByRoot)
		if err != nil {
			return nil, nil, nil, err
		}
		loweredRefs = append(loweredRefs, ref)
		for k, v := range specs {
			exprSpecs[k] = v
		}
	}
	return work, exprSpecs, loweredRefs, nil
}

func lowerOneLemonExpr(
	g *Grammar,
	pl precLookup,
	p *Production,
	arms []classifiedExprArm,
	roots []string,
	lrByRoot map[string]*lrModel,
) (LoweredPrecRef, map[string]ExprSpec, error) {
	altPos := Pos{File: g.Filename, Line: p.Line, Col: p.Col}

	var atomAlts []Alternative
	var prefixes []exprExpandedPrefix
	var infixes []exprExpandedInfix
	var postfixes []exprExpandedPostfix

	// Map each infix/postfix operator token already handled explicitly in expr.
	exprContToks := map[string]bool{}

	for _, arm := range arms {
		pPos := Pos{File: g.Filename, Line: arm.alt.Line, Col: arm.alt.Col}
		switch arm.kind {
		case armAtom:
			atomAlts = append(atomAlts, arm.alt)

		case armPrefix:
			if arm.redLvl == 0 {
				return LoweredPrecRef{}, nil, newSourceError(pPos, "prefix expression alternative in %s has no declared precedence", p.Name)
			}
			var lead []string
			if len(arm.opSyms) == 1 {
				mems, isTerm := expandTerminalMembers(g, arm.opSyms[0])
				if !isTerm {
					return LoweredPrecRef{}, nil, newSourceError(arm.opSyms[0].Pos, "nonterminal prefix operator %s in expr %s is outside admitted lowering", arm.opSyms[0].Name, p.Name)
				}
				lead = uniqueTokensInOrder(mems)
			}
			prefixes = append(prefixes, exprExpandedPrefix{
				prefixSyms: arm.opSyms,
				leadToks:   lead,
				redLvl:     arm.redLvl,
				redAssoc:   arm.redAssoc,
				pos:        pPos,
			})

		case armInfix:
			mems, isTerm := expandTerminalMembers(g, arm.opSyms[0])
			if !isTerm {
				return LoweredPrecRef{}, nil, newSourceError(arm.opSyms[0].Pos, "nonterminal infix operator %s in expr %s is outside admitted lowering", arm.opSyms[0].Name, p.Name)
			}
			if arm.redLvl == 0 {
				return LoweredPrecRef{}, nil, newSourceError(pPos, "infix rule in expr %s has no declared reduction precedence", p.Name)
			}
			tailMid := arm.opSyms[1:]
			for _, tok := range uniqueTokensInOrder(mems) {
				sLvl, sAssoc, hasPrec := pl.tokenPrec(tok)
				if !hasPrec {
					return LoweredPrecRef{}, nil, newSourceError(arm.opSyms[0].Pos, "infix operator %s in expr %s has no declared precedence", tok, p.Name)
				}
				exprContToks[tok] = true
				infixes = append(infixes, exprExpandedInfix{
					leadTok:    tok,
					shiftLvl:   sLvl,
					shiftAssoc: sAssoc,
					redLvl:     arm.redLvl,
					redAssoc:   arm.redAssoc,
					tailMid:    tailMid,
					pos:        pPos,
				})
			}

		case armPostfix:
			mems, isTerm := expandTerminalMembers(g, arm.opSyms[0])
			if !isTerm {
				return LoweredPrecRef{}, nil, newSourceError(arm.opSyms[0].Pos, "nonterminal postfix operator %s in expr %s is outside admitted lowering", arm.opSyms[0].Name, p.Name)
			}
			tailSyms := arm.opSyms[1:]
			for _, tok := range uniqueTokensInOrder(mems) {
				sLvl, _, hasPrec := pl.tokenPrec(tok)
				if !hasPrec {
					return LoweredPrecRef{}, nil, newSourceError(arm.opSyms[0].Pos, "postfix operator %s in expr %s has no declared precedence", tok, p.Name)
				}
				exprContToks[tok] = true
				postfixes = append(postfixes, exprExpandedPostfix{
					leadTok:  tok,
					shiftLvl: sLvl,
					tailSyms: tailSyms,
					pos:      pPos,
				})
			}
		}
	}

	// Collect tokens allowed in FOLLOW(p) across the LALR(1) automaton so we
	// know whether %nonassoc guards or %fallback expansions are sound.
	followExprToks := map[string]bool{}
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil {
			continue
		}
		if err := validateExprAutomatonSoundness(p.Name, lr, exprContToks, followExprToks, altPos); err != nil {
			return LoweredPrecRef{}, nil, err
		}
	}

	// Check uniform %fallback expansions affecting expr atom or continue operators.
	extraContFB, extraAtomFB, err := collectUniformExprFallbacks(g, p.Name, roots, lrByRoot, exprContToks, altPos)
	if err != nil {
		return LoweredPrecRef{}, nil, err
	}

	// Rewrite terminals inside atomAlts when uniform %fallback adds tokens.
	if len(extraAtomFB) > 0 {
		for i := range atomAlts {
			for j := range atomAlts[i].Symbols {
				s := &atomAlts[i].Symbols[j]
				mems, isTerm := expandTerminalMembers(g, *s)
				if !isTerm {
					continue
				}
				acc := make([]string, 0, len(mems))
				hasExtra := false
				for _, m := range mems {
					acc = append(acc, m)
					if ex := extraAtomFB[m]; len(ex) > 0 {
						hasExtra = true
						acc = append(acc, ex...)
					}
				}
				if hasExtra {
					s.Accepted = uniqueTokensInOrder(acc)
				}
			}
		}
	}

	// Determine whether any operator reduces at (redLvl, redAssoc) via Postfix
	// (split shift-vs-reduce prec or multi-token tail), and collect same-tier
	// tokens per level for %nonassoc split guards.
	tierOps := map[int][]string{}
	for _, inf := range infixes {
		tierOps[inf.shiftLvl] = append(tierOps[inf.shiftLvl], inf.leadTok)
	}
	for _, pf := range postfixes {
		tierOps[pf.shiftLvl] = append(tierOps[pf.shiftLvl], pf.leadTok)
	}
	for lvl, toks := range tierOps {
		u := uniqueTokensInOrder(toks)
		sort.Strings(u)
		tierOps[lvl] = u
	}

	// Ensure no lead token collides across incompatible infix/postfix roles.
	// Allow multiple postfix/split-infix arms on the same leadTok only when none
	// has empty tail and we verify distinctness cleanly.
	type leadBucket struct {
		infixes   []exprExpandedInfix
		postfixes []exprExpandedPostfix
	}
	byLead := map[string]*leadBucket{}
	var leadOrder []string
	for _, inf := range infixes {
		if byLead[inf.leadTok] == nil {
			byLead[inf.leadTok] = &leadBucket{}
			leadOrder = append(leadOrder, inf.leadTok)
		}
		byLead[inf.leadTok].infixes = append(byLead[inf.leadTok].infixes, inf)
	}
	for _, pf := range postfixes {
		if byLead[pf.leadTok] == nil {
			byLead[pf.leadTok] = &leadBucket{}
			leadOrder = append(leadOrder, pf.leadTok)
		}
		byLead[pf.leadTok].postfixes = append(byLead[pf.leadTok].postfixes, pf)
	}
	for _, tok := range leadOrder {
		b := byLead[tok]
		if len(b.infixes) > 1 || len(b.postfixes) > 1 || (len(b.infixes) > 0 && len(b.postfixes) > 0) {
			// Check whether merging into multiple TailAlts is unambiguous: all must
			// have non-empty tails with distinct leading symbols (never mixing
			// simple `expr OP expr` with `expr OP`).
			for _, pf := range b.postfixes {
				if len(pf.tailSyms) == 0 {
					return LoweredPrecRef{}, nil, newSourceError(pf.pos, "operator token %s mixes bare postfix with tailed rules in expr %s", tok, p.Name)
				}
			}
			// Check simple case where two arms share lead token; require distinct leading tokens.
			seenTailHead := map[string]bool{}
			for _, inf := range b.infixes {
				if len(inf.tailMid) == 0 {
					return LoweredPrecRef{}, nil, newSourceError(inf.pos, "ambiguous duplicate infix operator %s in expr %s", tok, p.Name)
				}
				hd := inf.tailMid[0].Name
				if len(inf.tailMid[0].Members) > 0 {
					hd = strings.Join(inf.tailMid[0].Members, "|")
				}
				if seenTailHead[hd] {
					return LoweredPrecRef{}, nil, newSourceError(inf.pos, "ambiguous multi-token tail head %s after %s in expr %s", hd, tok, p.Name)
				}
				seenTailHead[hd] = true
			}
			for _, pf := range b.postfixes {
				hd := pf.tailSyms[0].Name
				if len(pf.tailSyms[0].Members) > 0 {
					hd = strings.Join(pf.tailSyms[0].Members, "|")
				}
				if seenTailHead[hd] {
					return LoweredPrecRef{}, nil, newSourceError(pf.pos, "ambiguous multi-token tail head %s after %s in expr %s", hd, tok, p.Name)
				}
				seenTailHead[hd] = true
			}
		}
	}

	// Track which operators trigger split cutoffs `(redLvl, redAssoc)` and compute maxCutLvl.
	maxCutLvl := 0
	for _, inf := range infixes {
		isSimpleSame := len(inf.tailMid) == 0 && inf.shiftLvl == inf.redLvl && inf.shiftAssoc == inf.redAssoc && len(byLead[inf.leadTok].postfixes) == 0 && len(byLead[inf.leadTok].infixes) == 1
		if !isSimpleSame {
			if inf.redLvl > maxCutLvl {
				maxCutLvl = inf.redLvl
			}
		}
	}

	// Determine for each prefix whether it stays a native `prefix` op in expr
	// or moves into Atom with explicit expr__after(redLvl, redAssoc).
	var nativePrefixes []exprExpandedPrefix
	var atomPrefixes []exprExpandedPrefix
	for _, pref := range prefixes {
		hasSameTierNonAssoc := pref.redAssoc == PrecNonAssoc && len(tierOps[pref.redLvl]) > 0
		if len(pref.prefixSyms) == 1 && !hasSameTierNonAssoc && pref.redLvl > maxCutLvl {
			nativePrefixes = append(nativePrefixes, pref)
		} else {
			atomPrefixes = append(atomPrefixes, pref)
		}
	}

	atomName := reserveSynthProd(g, p.Name+"__atom", p.Line)

	// Lazily construct filtered expr__min cores for every needed `(cutLvl, cutAssoc)`!
	// Cache maps cutKey -> ruleName (either atomName, p.Name, or synthesized expr__min_k).
	cutCache := map[exprCutKey]string{}
	specs := map[string]ExprSpec{}
	var exprCores []string
	var pendingCuts []exprCutKey

	// Returns whether an infix/postfix operator at shiftLvl participates in cutoff (lvl, assoc).
	allowsShiftAtCut := func(shiftLvl int, lvl int, assoc PrecAssoc) bool {
		if lvl == 0 {
			return true
		}
		if shiftLvl > lvl {
			return true
		}
		if shiftLvl == lvl && assoc == PrecRight {
			return true
		}
		return false
	}

	hasAnyContinueOpAtCut := func(lvl int, assoc PrecAssoc) bool {
		for _, tok := range leadOrder {
			b := byLead[tok]
			sLvl := 0
			if len(b.infixes) > 0 {
				sLvl = b.infixes[0].shiftLvl
			} else if len(b.postfixes) > 0 {
				sLvl = b.postfixes[0].shiftLvl
			}
			if allowsShiftAtCut(sLvl, lvl, assoc) {
				return true
			}
		}
		return false
	}

	ensureCutTarget := func(lvl int, assoc PrecAssoc) string {
		if lvl == 0 {
			return p.Name
		}
		if !hasAnyContinueOpAtCut(lvl, assoc) {
			return atomName
		}
		key := exprCutKey{lvl: lvl, assoc: assoc}
		if existing, ok := cutCache[key]; ok {
			return existing
		}
		name := reserveSynthProd(g, fmt.Sprintf("%s__min_%d_%s", p.Name, lvl, assoc), p.Line)
		cutCache[key] = name
		pendingCuts = append(pendingCuts, key)
		return name
	}

	// Build atom alternatives (base atoms + atomPrefixes referencing ensureCutTarget).
	finalAtomAlts := make([]Alternative, 0, len(atomAlts)+len(atomPrefixes))
	finalAtomAlts = append(finalAtomAlts, atomAlts...)
	for _, ap := range atomPrefixes {
		target := ensureCutTarget(ap.redLvl, ap.redAssoc)
		syms := make([]RHSSymbol, 0, len(ap.prefixSyms)+1)
		syms = append(syms, ap.prefixSyms...)
		syms = append(syms, RHSSymbol{Name: target, Pos: ap.pos})
		var endGuard []string
		if ap.redAssoc == PrecNonAssoc && len(tierOps[ap.redLvl]) > 0 {
			for _, t := range tierOps[ap.redLvl] {
				if followExprToks[t] {
					return LoweredPrecRef{}, nil, newSourceError(ap.pos, "%%nonassoc prefix operator in expr %s conflicts with FOLLOW token %s", p.Name, t)
				}
				endGuard = append(endGuard, t)
			}
		}
		finalAtomAlts = append(finalAtomAlts, Alternative{
			Symbols:     syms,
			Line:        ap.pos.Line,
			Col:         ap.pos.Col,
			EndGuardNot: endGuard,
		})
	}
	g.ByName[atomName].Alternatives = finalAtomAlts

	// Build ops slice for a given cutoff (cutLvl == 0 means full expr p.Name).
	buildOpsForCut := func(exprName string, cutLvl int, cutAssoc PrecAssoc) ([]ExprOpSpec, error) {
		var ops []ExprOpSpec
		opIdx := 0

		// 1. Native prefixes
		for _, np := range nativePrefixes {
			pow := np.redLvl * 10
			if np.redAssoc == PrecLeft {
				pow++
			}
			for _, tok := range np.leadToks {
				ops = append(ops, ExprOpSpec{
					Form:  "prefix",
					Power: pow,
					Token: tok,
					Kind:  opKindName(exprName, "Prefix", opIdx),
				})
				opIdx++
			}
		}

		// 2. Infix / Postfix grouped by leadTok
		for _, tok := range leadOrder {
			b := byLead[tok]
			sLvl := 0
			if len(b.infixes) > 0 {
				sLvl = b.infixes[0].shiftLvl
			} else if len(b.postfixes) > 0 {
				sLvl = b.postfixes[0].shiftLvl
			}
			if !allowsShiftAtCut(sLvl, cutLvl, cutAssoc) {
				continue
			}

			// Emit this operator (and any uniform %fallback clones for this lead token).
			matchToks := append([]string{tok}, extraContFB[tok]...)
			matchToks = uniqueTokensInOrder(matchToks)

			isSimpleSingleInfix := len(b.infixes) == 1 && len(b.postfixes) == 0 && len(b.infixes[0].tailMid) == 0 &&
				b.infixes[0].shiftLvl == b.infixes[0].redLvl && b.infixes[0].shiftAssoc == b.infixes[0].redAssoc

			if isSimpleSingleInfix {
				inf := b.infixes[0]
				for _, mTok := range matchToks {
					ops = append(ops, ExprOpSpec{
						Form:  "infix",
						Assoc: string(inf.redAssoc),
						Power: inf.shiftLvl * 10,
						Token: mTok,
						Kind:  opKindName(exprName, "Infix", opIdx),
					})
					opIdx++
				}
				continue
			}

			// Build postfix tail alternatives.
			var tails [][]RHSSymbol
			for _, inf := range b.infixes {
				target := ensureCutTarget(inf.redLvl, inf.redAssoc)
				seq := make([]RHSSymbol, 0, len(inf.tailMid)+2)
				seq = append(seq, inf.tailMid...)
				rhsSym := RHSSymbol{Name: target, Pos: inf.pos}
				seq = append(seq, rhsSym)
				if inf.redAssoc == PrecNonAssoc && len(tierOps[inf.redLvl]) > 0 {
					for _, st := range tierOps[inf.redLvl] {
						if followExprToks[st] {
							return nil, newSourceError(inf.pos, "%%nonassoc split operator in expr %s conflicts with FOLLOW token %s", p.Name, st)
						}
					}
					seq = append(seq, RHSSymbol{GuardNot: append([]string(nil), tierOps[inf.redLvl]...)})
				}
				tails = append(tails, seq)
			}
			for _, pf := range b.postfixes {
				if len(pf.tailSyms) > 0 {
					tails = append(tails, pf.tailSyms)
				}
			}

			for _, mTok := range matchToks {
				ops = append(ops, ExprOpSpec{
					Form:     "postfix",
					Power:    sLvl * 10,
					Token:    mTok,
					Kind:     opKindName(exprName, "Postfix", opIdx),
					TailAlts: tails,
				})
				opIdx++
			}
		}
		return ops, nil
	}

	rootOps, err := buildOpsForCut(p.Name, 0, "")
	if err != nil {
		return LoweredPrecRef{}, nil, err
	}
	specs[p.Name] = ExprSpec{
		Name:  p.Name,
		Owner: p.Name,
		Atom:  atomName,
		Ops:   rootOps,
	}
	exprCores = append(exprCores, p.Name)
	p.Alternatives = []Alternative{{Symbols: []RHSSymbol{{Name: atomName, Pos: altPos}}, Line: p.Line, Col: p.Col}}

	for len(pendingCuts) > 0 {
		key := pendingCuts[0]
		pendingCuts = pendingCuts[1:]
		name := cutCache[key]
		cOps, err := buildOpsForCut(name, key.lvl, key.assoc)
		if err != nil {
			return LoweredPrecRef{}, nil, err
		}
		specs[name] = ExprSpec{
			Name:  name,
			Owner: p.Name,
			Atom:  atomName,
			Ops:   cOps,
		}
		exprCores = append(exprCores, name)
		g.ByName[name].Alternatives = []Alternative{{Symbols: []RHSSymbol{{Name: atomName, Pos: altPos}}, Line: p.Line, Col: p.Col}}
	}

	kind := "simple-expr"
	if len(exprCores) > 1 || maxCutLvl > 0 {
		kind = "split-shift-prec"
	}
	return LoweredPrecRef{
		Rule:      p.Name,
		Kind:      kind,
		ExprCores: exprCores,
	}, specs, nil
}

// validateExprAutomatonSoundness verifies that the LALR(1) automaton around expr
// has no external S/R or R/R interference entering or exiting expr that Pratt
// lowering cannot represent, and populates followExprToks.
func validateExprAutomatonSoundness(exprName string, lr *lrModel, exprContToks map[string]bool, followExprToks map[string]bool, exprPos Pos) error {
	for st, items := range lr.states {
		for _, it := range items {
			r := lr.rules[it.rule]
			// Check callers entering expr: blocked FIRST tokens at call site are unsupported on p.Expr.
			if it.dot < len(r.rhs) {
				sym := lr.syms[r.rhs[it.dot]]
				if sym.kind == lrSymNT && sym.name == exprName && r.lhs != exprName {
					ntID := sym.ntID
					for t := 0; t < len(lr.terms); t++ {
						if lr.firstNT[ntID][t] {
							act := lr.effective[st][t]
							if act.kind == actReduce || act.kind == actError {
								return newSourceError(r.lhsPos, "caller %s conflicts with entering expr %s on token %s", r.lhs, exprName, lr.terms[t])
							}
						}
					}
					// Collect caller FOLLOW(expr) tokens from goto(st, expr).
					q := lr.transitions[st][sym.id]
					for t := 0; t < len(lr.terms); t++ {
						if lr.effective[q][t].kind == actShift || lr.effective[q][t].kind == actReduce || lr.effective[q][t].kind == actAccept {
							if !exprContToks[lr.terms[t]] {
								followExprToks[lr.terms[t]] = true
							}
						}
					}
				}
			}

			// Check reductions of expr rules at caller boundary.
			if r.lhs == exprName && it.dot == len(r.rhs) {
				for t := 0; t <= lr.termEOF; t++ {
					if !lr.reductionExpected(st, r.id, t) {
						continue
					}
					tName := lr.termName(t)
					// Only inspect FOLLOW tokens that are NOT internal expr operators
					// (internal operators resolve inside p.Expr).
					if t != lr.termEOF && exprContToks[tName] {
						continue
					}
					if t != lr.termEOF {
						followExprToks[tName] = true
					}
					act := lr.effective[st][t]
					okExprExit := act.kind == actAccept || (act.kind == actReduce && lr.rules[act.ruleID].lhs == exprName)
					if !okExprExit {
						return newSourceError(r.lhsPos, "LALR(1) conflict or %%fallback on FOLLOW(%s) token %s cannot be preserved cleanly by expr lowering", exprName, tName)
					}
				}
			}
		}
	}
	_ = exprPos
	return nil
}

// collectUniformExprFallbacks inspects %fallback chains on expr automaton states
// and returns (extraContFB[targetOpTok] -> []srcs, extraAtomFB[targetAtomTok] -> []srcs)
// or fails closed when a fallback behaves non-uniformly across expr states.
func collectUniformExprFallbacks(
	g *Grammar,
	exprName string,
	roots []string,
	lrByRoot map[string]*lrModel,
	exprContToks map[string]bool,
	exprPos Pos,
) (map[string][]string, map[string][]string, error) {
	extraContFB := map[string][]string{}
	extraAtomFB := map[string][]string{}
	if len(g.FallbackMap) == 0 {
		return extraContFB, extraAtomFB, nil
	}

	srcs := make([]string, 0, len(g.FallbackMap))
	for src := range g.FallbackMap {
		srcs = append(srcs, src)
	}
	sort.Strings(srcs)

	for _, src := range srcs {
		var contShiftTarget string
		var atomTarget string

		fbTargetName := func(lr *lrModel, st, srcID int) string {
			if _, ok := lr.explicitTable[st][srcID]; ok {
				return ""
			}
			for cur := srcID; cur != lr.termEOF; {
				fb := lr.fallbackNext[cur]
				if fb < 0 {
					break
				}
				cur = fb
				if act, ok := lr.explicitTable[st][cur]; ok && act.kind == actShift {
					return lr.terms[cur]
				}
			}
			return ""
		}

		collectStates := func(lr *lrModel) (map[int]bool, map[int]bool) {
			entryStates := map[int]bool{}
			contStates := map[int]bool{}
			for st, items := range lr.states {
				for _, it := range items {
					r := lr.rules[it.rule]
					if r.lhs == exprName && it.dot == 0 {
						entryStates[st] = true
					}
					if r.lhs == exprName && it.dot == 1 && len(r.rhs) >= 2 && lr.syms[r.rhs[0]].name == exprName {
						contStates[st] = true
					}
				}
			}
			return entryStates, contStates
		}

		// Pass 1: discover uniform continue and atom fallback targets across all roots.
		for _, root := range roots {
			lr := lrByRoot[root]
			if lr == nil || lr.ruleIndex[exprName] == nil {
				continue
			}
			srcID, ok := lr.termIndex[src]
			if !ok {
				continue
			}
			entryStates, contStates := collectStates(lr)

			for st := range contStates {
				if _, explicit := lr.explicitTable[st][srcID]; explicit {
					continue
				}
				if lr.effective[st][srcID].kind == actShift {
					tgtTok := fbTargetName(lr, st, srcID)
					if tgtTok == "" || !exprContToks[tgtTok] {
						return nil, nil, newSourceError(exprPos, "context-sensitive %%fallback on %s across expr %s operator states is outside admitted lowering", src, exprName)
					}
					if contShiftTarget == "" {
						contShiftTarget = tgtTok
					} else if contShiftTarget != tgtTok {
						return nil, nil, newSourceError(exprPos, "context-sensitive %%fallback on %s across expr %s operator states is outside admitted lowering", src, exprName)
					}
				}
			}

			for st := range entryStates {
				if _, explicit := lr.explicitTable[st][srcID]; explicit {
					continue
				}
				if lr.effective[st][srcID].kind == actShift {
					tgtTok := fbTargetName(lr, st, srcID)
					if tgtTok != "" && tgtTok != src {
						if atomTarget == "" {
							atomTarget = tgtTok
						} else if atomTarget != tgtTok {
							return nil, nil, newSourceError(exprPos, "context-sensitive %%fallback on %s across atom states of expr %s is outside admitted lowering", src, exprName)
						}
					}
				}
			}
		}

		// Pass 2: verify every root's continue/entry states honor the discovered targets uniformly.
		for _, root := range roots {
			lr := lrByRoot[root]
			if lr == nil || lr.ruleIndex[exprName] == nil {
				continue
			}
			srcID, ok := lr.termIndex[src]
			if !ok {
				continue
			}
			entryStates, contStates := collectStates(lr)

			if contShiftTarget != "" && !exprContToks[src] {
				if tgtID, ok := lr.termIndex[contShiftTarget]; ok {
					for st := range contStates {
						if lr.effective[st][tgtID].kind == actShift {
							act := lr.effective[st][srcID]
							if act.kind != actShift || act.nextState != lr.effective[st][tgtID].nextState {
								return nil, nil, newSourceError(exprPos, "context-sensitive %%fallback on %s is blocked in some expr %s states", src, exprName)
							}
						}
					}
				}
			}
			if atomTarget != "" {
				if tgtID, ok := lr.termIndex[atomTarget]; ok {
					for st := range entryStates {
						for symID, nSt := range lr.transitions[st] {
							sym := lr.syms[symID]
							if sym.kind == lrSymNT {
								continue
							}
							hasTgt := false
							for _, m := range sym.members {
								if m == tgtID {
									hasTgt = true
									break
								}
							}
							if !hasTgt {
								continue
							}
							act := lr.effective[st][srcID]
							if act.kind != actShift || act.nextState != nSt {
								return nil, nil, newSourceError(exprPos, "context-sensitive %%fallback on %s diverges across atom states of expr %s", src, exprName)
							}
						}
					}
				}
			}
		}

		if contShiftTarget != "" && !exprContToks[src] {
			extraContFB[contShiftTarget] = append(extraContFB[contShiftTarget], src)
		}
		if atomTarget != "" {
			extraAtomFB[atomTarget] = append(extraAtomFB[atomTarget], src)
		}
	}

	return extraContFB, extraAtomFB, nil
}
