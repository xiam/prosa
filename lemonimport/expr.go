package lemonimport

import (
	"fmt"
	"slices"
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

	aliasTails         []int                     // alternatives checked against original infix helper actions
	aliasSuffixAlts    []int                     // alternatives ending in an optional marker and operand
	postfixHelperTails map[int]postfixHelperTail // original rule and start of each consuming helper tail
	sharedLead         bool
}

// ExprSpec describes a generated Prosa `expr` declaration.
type ExprSpec struct {
	Name  string
	Owner string
	Atom  string
	Ops   []ExprOpSpec

	contextualAtoms map[string]string // fallback source -> atom terminal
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
	altIndex   int
	pos        Pos
}

type exprExpandedPostfix struct {
	leadTok  string
	shiftLvl int
	tailSyms []RHSSymbol
	pos      Pos
	helper   string
	origin   postfixHelperTail
}

type postfixHelperTail struct {
	altIndex   int
	helperRest int // number of helper symbols in the emitted tail after its lead
}

type exprExpandedPrefix struct {
	prefixSyms []RHSSymbol // excludes trailing expr; len==1 single-token, len>1 multi-token
	leadToks   []string    // expanded members when len(prefixSyms)==1
	redLvl     int
	redAssoc   PrecAssoc
	altIndex   int
	pos        Pos
}

type exprLeadBucket struct {
	infixes   []exprExpandedInfix
	postfixes []exprExpandedPostfix
	aliases   []exprAliasTail
}

// A single helper's alternatives already share its original LR reduction
// checks. A bucket containing ordinary forms or multiple helpers needs proof
// that the common lead belongs to those forms in every original context.
func (b *exprLeadBucket) shared() bool {
	if len(b.infixes)+len(b.postfixes)+len(b.aliases) < 2 {
		return false
	}
	if len(b.infixes) > 0 {
		return true
	}
	if len(b.aliases) > 0 {
		if len(b.postfixes) > 0 {
			return true
		}
		for _, tail := range b.aliases[1:] {
			if tail.helper != b.aliases[0].helper {
				return true
			}
		}
		return false
	}
	helper := b.postfixes[0].helper
	for _, tail := range b.postfixes[1:] {
		if helper == "" || tail.helper != helper {
			return true
		}
	}
	return false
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
	aliasInfo, err := collectExprAliases(g, p, arms, pl)
	if err != nil {
		return LoweredPrecRef{}, nil, err
	}
	aliases, aliasLeads, suffixes := aliasInfo.byLead, aliasInfo.leadOrder, aliasInfo.suffixes
	for _, tok := range aliasLeads {
		if _, _, ok := pl.tokenPrec(tok); !ok {
			return LoweredPrecRef{}, nil, newSourceError(aliases[tok][0].pos, "infix operator %s in expr %s has no declared shift precedence", tok, p.Name)
		}
		exprContToks[tok] = true
	}

	postfixHelpers := map[string]*exprAlias{}
	var postfixHelperLeads []string
	postfixHelperArms := map[int]bool{}
	for altIndex, arm := range arms {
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
				altIndex:   altIndex,
				pos:        pPos,
			})

		case armInfix:
			mems, isTerm := expandTerminalMembers(g, arm.opSyms[0])
			if !isTerm {
				// Nonterminal operator helpers were validated separately.
				continue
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
					altIndex:   altIndex,
					pos:        pPos,
				})
			}

		case armPostfix:
			mems, isTerm := expandTerminalMembers(g, arm.opSyms[0])
			if !isTerm {
				ops, err := expandPostfixHelper(g, pl, p.Name, arm, altIndex)
				if err != nil {
					return LoweredPrecRef{}, nil, err
				}
				op := arm.opSyms[0]
				postfixHelpers[op.Name] = &exprAlias{name: op.Name, pos: op.Pos}
				postfixHelperArms[altIndex] = true
				for _, pf := range ops {
					exprContToks[pf.leadTok] = true
					postfixHelperLeads = append(postfixHelperLeads, pf.leadTok)
				}
				postfixes = append(postfixes, ops...)
				continue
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
					origin:   postfixHelperTail{altIndex: altIndex},
					pos:      pPos,
				})
			}
		}
	}

	postfixHelperLeads = uniqueTokensInOrder(postfixHelperLeads)

	// Collect tokens allowed in FOLLOW(p) across the LALR(1) automaton so we
	// know whether %nonassoc guards or %fallback expansions are sound.
	followExprToks := map[string]bool{}
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil {
			continue
		}
		if err := validateExprAutomatonSoundness(p.Name, lr, exprContToks, suffixes, followExprToks); err != nil {
			return LoweredPrecRef{}, nil, err
		}
	}

	// Collect %fallback expansions for expression atoms and operators.
	fallbacks, err := collectUniformExprFallbacks(g, p.Name, roots, lrByRoot, exprContToks, altPos)
	if err != nil {
		return LoweredPrecRef{}, nil, err
	}

	extraContFB, extraAtomFB := fallbacks.operators, fallbacks.atoms

	// Add fallback tokens to the shared atom before proving contextual entry guards.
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
	for _, tok := range aliasLeads {
		lvl, _, _ := pl.tokenPrec(tok)
		tierOps[lvl] = append(tierOps[lvl], tok)
	}
	for lvl, toks := range tierOps {
		u := uniqueTokensInOrder(toks)
		sort.Strings(u)
		tierOps[lvl] = u
	}

	byLead := map[string]*exprLeadBucket{}
	var leadOrder []string
	bucket := func(lead string) *exprLeadBucket {
		if byLead[lead] == nil {
			byLead[lead] = &exprLeadBucket{}
			leadOrder = append(leadOrder, lead)
		}
		return byLead[lead]
	}
	for _, inf := range infixes {
		b := bucket(inf.leadTok)
		b.infixes = append(b.infixes, inf)
	}
	for _, pf := range postfixes {
		b := bucket(pf.leadTok)
		b.postfixes = append(b.postfixes, pf)
		if pf.helper != "" && len(extraContFB[pf.leadTok]) != 0 {
			return LoweredPrecRef{}, nil, newSourceError(pf.pos, "nonterminal postfix operator lead %s cannot receive %%fallback in expr %s", pf.leadTok, p.Name)
		}
	}
	for _, tok := range aliasLeads {
		if len(extraContFB[tok]) != 0 {
			return LoweredPrecRef{}, nil, newSourceError(aliases[tok][0].pos, "nonterminal infix operator lead %s cannot receive %%fallback in expr %s", tok, p.Name)
		}
		bucket(tok).aliases = aliases[tok]
	}
	sharedLeads := map[string]sharedExprLead{}
	sharedOrdinaryRules := map[int]bool{}
	operatorHelpers := map[string]bool{}
	for _, tok := range leadOrder {
		b := byLead[tok]
		for _, tail := range b.aliases {
			operatorHelpers[tail.helper] = true
		}
		for _, tail := range b.postfixes {
			if tail.helper != "" {
				operatorHelpers[tail.helper] = true
			}
		}
		if b.shared() {
			lead := newSharedExprLead(b)
			if _, fallback := g.FallbackMap[tok]; fallback && len(lead.helpers) > 0 {
				return LoweredPrecRef{}, nil, newSourceError(lead.pos, "shared operator lead %s with a helper in expr %s cannot participate in %%fallback", tok, p.Name)
			}
			sharedLeads[tok] = lead
			for index := range lead.ordinary {
				sharedOrdinaryRules[index] = true
			}
		}
	}
	// Every shared ordinary rule is checked for each reaching root before
	// the expression-wide priority checks can rely on its guarded reductions.
	var provedReduction func(lrRule) bool
	if len(sharedLeads) > 0 {
		provedReduction = func(r lrRule) bool { return sharedOrdinaryRules[r.altIdx] }
	}
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil || len(lr.ruleIndex[p.Name]) == 0 {
			continue
		}
		for _, tok := range leadOrder {
			if lead, shared := sharedLeads[tok]; shared {
				if err := validateSharedExprLead(p.Name, tok, extraContFB[tok], lead, exprContToks, operatorHelpers, lr); err != nil {
					return LoweredPrecRef{}, nil, err
				}
			}
		}
		for _, tok := range leadOrder {
			lead, shared := sharedLeads[tok]
			if !shared {
				continue
			}
			if !hasOperatorPriority(p.Name, []string{tok}, lr, func(r lrRule, dot int) bool {
				return lead.ownsPrefix(p.Name, r, dot, nil)
			}, provedReduction) {
				return LoweredPrecRef{}, nil, newSourceError(lead.pos, "cannot prove priority of shared operator lead %s in expr %s for root %s", tok, p.Name, lr.root)
			}
		}
		if len(postfixHelperLeads) > 0 {
			if err := validatePostfixHelpers(p.Name, postfixHelperArms, postfixHelpers, postfixHelperLeads, sharedLeads, provedReduction, lr); err != nil {
				return LoweredPrecRef{}, nil, err
			}
		}
	}
	if err := validateExprAliases(p.Name, aliasInfo, roots, lrByRoot, provedReduction); err != nil {
		return LoweredPrecRef{}, nil, err
	}

	// Track split cutoffs before deciding which prefixes can stay native.
	maxCutLvl := 0
	hasHelperTail := len(postfixHelperLeads) != 0
	for _, tok := range aliasLeads {
		for _, tail := range aliases[tok] {
			hasHelperTail = hasHelperTail || tail.required
			if tail.firstLevel > 0 {
				if err := checkMarkerCut(tail.suffix.Name, tail.firstLevel, infixes, postfixes, aliasLeads, pl, tail.pos); err != nil {
					return LoweredPrecRef{}, nil, err
				}
			}
			maxCutLvl = max(maxCutLvl, tail.cut.lvl)
		}
	}

	infixEndGuards := map[int][]string{}
	for _, inf := range infixes {
		if inf.redAssoc != PrecNonAssoc {
			continue
		}
		if _, checked := infixEndGuards[inf.altIndex]; checked {
			continue
		}
		guard := tierOps[inf.redLvl]
		if len(sharedLeads) > 0 {
			var err error
			guard, err = sharedNonassocEndGuard(p.Name, inf.altIndex, inf.pos, guard, roots, lrByRoot)
			if err != nil {
				return LoweredPrecRef{}, nil, err
			}
		}
		infixEndGuards[inf.altIndex] = guard
	}

	canBeNativeInfix := func(inf exprExpandedInfix) bool {
		b := byLead[inf.leadTok]
		if len(b.infixes) != 1 || len(b.postfixes) != 0 || len(b.aliases) != 0 ||
			len(inf.tailMid) != 0 || inf.shiftLvl != inf.redLvl || inf.shiftAssoc != inf.redAssoc {
			return false
		}
		return inf.redAssoc != PrecNonAssoc || (!hasHelperTail &&
			len(infixEndGuards[inf.altIndex]) == len(tierOps[inf.redLvl]))
	}
	// LeafKit only checks and clears its nonassociative bar on a native
	// infix. A same-tier postfix can bypass that check. A weaker postfix
	// can keep the bar active if it has no final operand or that operand's
	// cutoff excludes the tier. Check all emitted continuations, including
	// unshared ones. Making an infix local in another tier does not change
	// this result: a native candidate's shift and reduction levels agree.
	postfixNeedsLocalGuard := func(level int) bool {
		if len(sharedLeads) == 0 {
			return false
		}
		for _, tok := range leadOrder {
			if pl.level[tok] > level {
				continue
			}
			bucket := byLead[tok]
			if len(bucket.infixes) == 1 && canBeNativeInfix(bucket.infixes[0]) {
				continue
			}
			if pl.level[tok] == level || len(bucket.postfixes) > 0 {
				return true
			}
			for _, branch := range bucket.infixes {
				if branch.redLvl >= level {
					return true
				}
			}
			for _, branch := range bucket.aliases {
				if branch.cut.lvl >= level {
					return true
				}
			}
		}
		return false
	}
	isNativeInfix := func(inf exprExpandedInfix) bool {
		return canBeNativeInfix(inf) && (inf.redAssoc != PrecNonAssoc || !postfixNeedsLocalGuard(inf.redLvl))
	}
	for _, inf := range infixes {
		if isNativeInfix(inf) {
			continue
		}
		maxCutLvl = max(maxCutLvl, inf.redLvl)
		for _, token := range infixEndGuards[inf.altIndex] {
			if (hasHelperTail || len(sharedLeads) > 0) && len(extraContFB[token]) > 0 {
				return LoweredPrecRef{}, nil, newSourceError(inf.pos, "cannot preserve fallback to nonassociative operator %s across postfix tails", token)
			}
			if followExprToks[token] {
				return LoweredPrecRef{}, nil, newSourceError(inf.pos, "%%nonassoc split operator in expr %s conflicts with FOLLOW token %s", p.Name, token)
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
			sLvl, _, _ := pl.tokenPrec(tok)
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
		if len(nativePrefixes) == 0 && !hasAnyContinueOpAtCut(lvl, assoc) {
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
		if ap.redAssoc == PrecNonAssoc {
			endGuard = tierOps[ap.redLvl]
			if len(sharedLeads) > 0 {
				var err error
				endGuard, err = sharedNonassocEndGuard(p.Name, ap.altIndex, ap.pos, endGuard, roots, lrByRoot)
				if err != nil {
					return LoweredPrecRef{}, nil, err
				}
			}
			for _, t := range endGuard {
				if len(sharedLeads) > 0 && len(extraContFB[t]) > 0 {
					return LoweredPrecRef{}, nil, newSourceError(ap.pos, "cannot preserve fallback to nonassociative operator %s after a prefix in expr %s", t, p.Name)
				}
				if followExprToks[t] {
					return LoweredPrecRef{}, nil, newSourceError(ap.pos, "%%nonassoc prefix operator in expr %s conflicts with FOLLOW token %s", p.Name, t)
				}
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
			sLvl, _, _ := pl.tokenPrec(tok)
			if !allowsShiftAtCut(sLvl, cutLvl, cutAssoc) {
				continue
			}
			b := byLead[tok]

			// Emit this operator (and any uniform %fallback clones for this lead token).
			matchToks := append([]string{tok}, extraContFB[tok]...)
			matchToks = uniqueTokensInOrder(matchToks)

			if len(b.infixes) == 1 && isNativeInfix(b.infixes[0]) {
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
			var aliasTails, suffixAlts []int
			helperTails := map[int]postfixHelperTail{}
			for _, inf := range b.infixes {
				target := ensureCutTarget(inf.redLvl, inf.redAssoc)
				seq := make([]RHSSymbol, 0, len(inf.tailMid)+2)
				seq = append(seq, inf.tailMid...)
				rhsSym := RHSSymbol{Name: target, Pos: inf.pos}
				seq = append(seq, rhsSym)
				if guard := infixEndGuards[inf.altIndex]; len(guard) > 0 {
					seq = append(seq, RHSSymbol{GuardNot: slices.Clone(guard)})
				}
				tails = append(tails, seq)
			}
			for _, pf := range b.postfixes {
				if pf.helper != "" {
					helperTails[len(tails)] = pf.origin
				}
				tails = append(tails, slices.Clone(pf.tailSyms))
			}
			for _, tail := range b.aliases {
				operand := RHSSymbol{Name: ensureCutTarget(tail.cut.lvl, tail.cut.assoc), Pos: tail.pos}
				var seq []RHSSymbol
				if tail.second.Name != "" || len(tail.second.Members) > 0 {
					seq = append(seq, tail.second)
				}
				first := operand
				if tail.required {
					first.Name = ensureCutTarget(tail.firstLevel, PrecLeft)
				}
				seq = append(seq, first)
				if tail.suffix.Name != "" {
					if !tail.required {
						suffixAlts = append(suffixAlts, len(tails))
					}
					seq = append(seq, tail.suffix, operand)
				}
				aliasTails = append(aliasTails, len(tails))
				tails = append(tails, seq)
			}
			if len(tails) == 1 && len(tails[0]) == 0 {
				tails = nil
			}
			_, shared := sharedLeads[tok]

			for _, mTok := range matchToks {
				ops = append(ops, ExprOpSpec{
					Form:               "postfix",
					Power:              sLvl * 10,
					Token:              mTok,
					Kind:               opKindName(exprName, "Postfix", opIdx),
					TailAlts:           tails,
					postfixHelperTails: helperTails,
					aliasTails:         aliasTails,
					aliasSuffixAlts:    suffixAlts,
					sharedLead:         shared || len(aliasTails) > 1,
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
		Name:            p.Name,
		Owner:           p.Name,
		Atom:            atomName,
		Ops:             rootOps,
		contextualAtoms: fallbacks.contextualAtoms,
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

func expandPostfixHelper(g *Grammar, pl precLookup, expr string, arm classifiedExprArm, altIndex int) ([]exprExpandedPostfix, error) {
	op := arm.opSyms[0]
	if arm.alt.Prec == "" || arm.redLvl == 0 {
		return nil, newSourceError(op.Pos, "nonterminal postfix operator %s in %s requires explicit rule precedence", op.Name, expr)
	}
	if len(arm.opSyms) == 1 {
		return nil, newSourceError(op.Pos, "nonterminal postfix operator %s in %s requires a consuming tail", op.Name, expr)
	}
	var expanded []exprExpandedPostfix
	for _, alt := range g.ByName[op.Name].Alternatives {
		pos := Pos{File: g.Filename, Line: alt.Line, Col: alt.Col}
		if len(alt.Symbols) < 1 || len(alt.Symbols) > 2 || alt.Prec != "" {
			return nil, newSourceError(pos, "nonterminal postfix operator %s requires one- or two-terminal helper alternatives without precedence annotations", op.Name)
		}
		leads, terminal := expandTerminalMembers(g, alt.Symbols[0])
		if !terminal {
			return nil, newSourceError(alt.Symbols[0].Pos, "nonterminal postfix operator %s requires terminal helper symbols", op.Name)
		}
		rest := alt.Symbols[1:]
		if len(rest) > 0 {
			if _, terminal := expandTerminalMembers(g, rest[0]); !terminal {
				return nil, newSourceError(rest[0].Pos, "nonterminal postfix operator %s requires terminal helper symbols", op.Name)
			}
		}
		tail := append(slices.Clone(rest), arm.opSyms[1:]...)
		for _, lead := range uniqueTokensInOrder(leads) {
			level, _, ok := pl.tokenPrec(lead)
			if !ok {
				return nil, newSourceError(pos, "nonterminal postfix operator lead %s in %s has no declared shift precedence", lead, expr)
			}
			expanded = append(expanded, exprExpandedPostfix{
				leadTok: lead, shiftLvl: level, tailSyms: tail, pos: op.Pos, helper: op.Name,
				origin: postfixHelperTail{altIndex: altIndex, helperRest: len(rest)},
			})
		}
	}
	return expanded, nil
}

func validatePostfixHelpers(expr string, arms map[int]bool, helpers map[string]*exprAlias, leads []string, shared map[string]sharedExprLead, provedReduction func(lrRule) bool, lr *lrModel) error {
	for _, rule := range lr.rules {
		for dot, sid := range rule.rhs {
			sym := lr.syms[sid]
			if sym.kind == lrSymNT && helpers[sym.name] != nil && (rule.lhs != expr || dot != 1 || !arms[rule.altIdx]) {
				return newSourceError(rule.rhsPos[dot], "nonterminal postfix operator %s also occurs outside its expression operator position for root %s", sym.name, lr.root)
			}
		}
		if rule.lhs != expr || !arms[rule.altIdx] {
			continue
		}
		consumes := false
		for _, sid := range rule.rhs[2:] {
			sym := lr.syms[sid]
			consumes = consumes || sym.kind != lrSymNT || !lr.nullable[sym.ntID]
		}
		if !consumes {
			return newSourceError(rule.rhsPos[1], "nonterminal postfix operator %s in %s requires a consuming tail", lr.syms[rule.rhs[1]].name, expr)
		}
	}
	for state, items := range lr.states {
		for _, item := range items {
			rule := lr.rules[item.rule]
			if rule.lhs != expr || !arms[rule.altIdx] {
				continue
			}
			switch item.dot {
			case 1:
				if err := validatePostfixHelperEntry(expr, state, rule, shared, lr); err != nil {
					return err
				}
			case len(rule.rhs):
				for token := 0; token <= lr.termEOF; token++ {
					if lr.reductionBlocked(state, rule, token) {
						return newSourceError(rule.lhsPos, "Lemon postfix rule for %s cannot preserve its reduction on %s for root %s", expr, lr.termName(token), lr.root)
					}
				}
			}
		}
	}
	// A lead must reach the helper after any precedence reductions. An
	// enclosing caller cannot shift where an atom's reduction is needed.
	for _, lead := range leads {
		if _, alreadyChecked := shared[lead]; alreadyChecked {
			continue
		}
		if !hasAliasPriority(expr, []string{lead}, helpers, provedReduction, lr) {
			first := lr.rules[lr.ruleIndex[expr][0]]
			return newSourceError(first.lhsPos, "cannot prove postfix operator priority in expr %s for root %s", expr, lr.root)
		}
	}
	return nil
}

func validatePostfixHelperEntry(expr string, state int, enclosing lrRule, shared map[string]sharedExprLead, lr *lrModel) error {
	helperID := enclosing.rhs[1]
	helper := lr.syms[helperID].name
	afterHelper := lr.transitions[state][helperID]
	for _, rid := range lr.ruleIndex[helper] {
		rule := lr.rules[rid]
		path := state
		for i, sid := range rule.rhs {
			next, ok := lr.transitions[path][sid]
			if !ok {
				return newSourceError(rule.rhsPos[i], "missing Lemon transition for postfix operator %s for root %s", helper, lr.root)
			}
			shift := lrAction{kind: actShift, nextState: next}
			for t, act := range lr.effective[path][:lr.termEOF] {
				declared := slices.Contains(lr.syms[sid].members, t)
				if declared == act.equal(shift) {
					if !declared {
						continue
					}
					// A shared first token was checked against every
					// advancing operator item in validateSharedExprLead.
					if _, proved := shared[lr.terms[t]]; i == 0 && proved {
						continue
					}
					for _, item := range lr.states[next] {
						competing := lr.rules[item.rule]
						if item.dot == 0 || competing.lhs == helper {
							continue
						}
						if i == 0 || slices.ContainsFunc(lr.syms[rule.rhs[0]].members, func(member int) bool {
							return !shared[lr.terms[member]].ownsPrefix(expr, competing, item.dot-1, rule.rhs[:i])
						}) {
							return newSourceError(competing.rhsPos[item.dot-1], "postfix operator %s shares a shift on %s with %s for root %s", helper, lr.terms[t], competing.lhs, lr.root)
						}
					}
					continue
				}
				if i == 0 && declared && act.kind == actReduce {
					reduced := lr.rules[act.ruleID]
					level := lr.termPrecLevel[t]
					if reduced.lhs == expr && len(reduced.rhs) >= 2 && (reduced.precLevel > level ||
						(reduced.precLevel == level && lr.termPrecAssoc[t] == PrecLeft)) {
						continue
					}
				}
				return newSourceError(rule.rhsPos[i], "postfix operator %s has a conflicting shift or %%fallback on %s for root %s", helper, lr.terms[t], lr.root)
			}
			path = next
		}
		for token := 0; token <= lr.termEOF; token++ {
			if lr.reductionBlocked(path, rule, token) {
				return newSourceError(rule.lhsPos, "Lemon postfix operator %s cannot preserve its helper reduction on %s for root %s", helper, lr.termName(token), lr.root)
			}
		}
		if !lr.reductionGotos[path][rid][afterHelper] {
			return newSourceError(rule.lhsPos, "missing Lemon reduction goto for postfix operator %s for root %s", helper, lr.root)
		}
	}
	return nil
}

// validateExprAutomatonSoundness verifies that the LALR(1) automaton around expr
// has no external S/R or R/R interference entering or exiting expr that Pratt
// lowering cannot represent, and populates followExprToks.
func validateExprAutomatonSoundness(exprName string, lr *lrModel, exprContToks, suffixes, followExprToks map[string]bool) error {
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
					if t != lr.termEOF && (exprContToks[tName] || suffixes[tName]) {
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
	return nil
}

type exprFallbacks struct {
	operators, atoms map[string][]string
	contextualAtoms  map[string]string
}

// collectUniformExprFallbacks inspects %fallback chains on expr automaton states
// and collects expansions for operator and atom terminals. Operator fallback
// must be uniform. The ordinary lowering pass must prove that each non-uniform
// atom fallback has a guardable entrance into the shared expression.
func collectUniformExprFallbacks(
	g *Grammar,
	exprName string,
	roots []string,
	lrByRoot map[string]*lrModel,
	exprContToks map[string]bool,
	exprPos Pos,
) (exprFallbacks, error) {
	result := exprFallbacks{
		operators:       map[string][]string{},
		atoms:           map[string][]string{},
		contextualAtoms: map[string]string{},
	}
	if len(g.FallbackMap) == 0 {
		return result, nil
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
			action, hit := lr.actionAt(st, srcID)
			if action.kind == actShift && hit >= 0 && hit != srcID {
				return lr.termName(hit)
			}
			return ""
		}

		collectStates := func(lr *lrModel) (entryStates, contStates []int) {
			for st, items := range lr.states {
				entry, continuation := false, false
				for _, it := range items {
					r := lr.rules[it.rule]
					if r.lhs != exprName {
						continue
					}
					entry = entry || it.dot == 0
					continuation = continuation || it.dot == 1 && len(r.rhs) >= 2 && lr.syms[r.rhs[0]].name == exprName
				}
				if entry {
					entryStates = append(entryStates, st)
				}
				if continuation {
					contStates = append(contStates, st)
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

			for _, st := range contStates {
				target := fbTargetName(lr, st, srcID)
				if target == "" {
					continue
				}
				if !exprContToks[target] || (contShiftTarget != "" && contShiftTarget != target) {
					return exprFallbacks{}, newSourceError(exprPos, "context-sensitive %%fallback on %s across expr %s operator states is outside admitted lowering", src, exprName)
				}
				contShiftTarget = target
			}

			for _, st := range entryStates {
				target := fbTargetName(lr, st, srcID)
				if target == "" {
					continue
				}
				if atomTarget != "" && atomTarget != target {
					return exprFallbacks{}, newSourceError(exprPos, "context-sensitive %%fallback on %s in atom states of expr %s reaches both %s and %s under selected root %s", src, exprName, atomTarget, target, root)
				}
				atomTarget = target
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
					for _, st := range contStates {
						if lr.effective[st][tgtID].kind == actShift {
							act := lr.effective[st][srcID]
							if act.kind != actShift || act.nextState != lr.effective[st][tgtID].nextState {
								return exprFallbacks{}, newSourceError(exprPos, "context-sensitive %%fallback on %s is blocked in some expr %s states", src, exprName)
							}
						}
					}
				}
			}
			if atomTarget != "" {
				if tgtID, ok := lr.termIndex[atomTarget]; ok {
					for _, st := range entryStates {
						for symID := range lr.transitions[st] {
							if slices.Contains(lr.syms[symID].members, tgtID) && !lr.shiftedSymbol(st, srcID, symID) {
								result.contextualAtoms[src] = atomTarget
							}
						}
					}
				}
			}
		}

		if contShiftTarget != "" && !exprContToks[src] {
			result.operators[contShiftTarget] = append(result.operators[contShiftTarget], src)
		}
		if atomTarget != "" {
			result.atoms[atomTarget] = append(result.atoms[atomTarget], src)
		}
	}

	return result, nil
}
