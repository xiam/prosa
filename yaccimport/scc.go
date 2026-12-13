package yaccimport

import (
	"fmt"
	"sort"
)

// LoweredSCCRef records a mutual binary-operator SCC mechanically lowered into
// acyclic stratified or bracketed EBNF rules.
type LoweredSCCRef struct {
	Rules []string `json:"rules"`
	Kind  string   `json:"kind"` // "stratified-binary" or "bracketed-join"
}

type precLookup struct {
	level map[string]int
	assoc map[string]PrecAssoc
}

func buildPrecLookup(g *Grammar) precLookup {
	pl := precLookup{
		level: map[string]int{},
		assoc: map[string]PrecAssoc{},
	}
	for idx, tier := range g.Precedence {
		lvl := idx + 1 // 1-based; higher binds tighter
		for _, sym := range tier.Symbols {
			key := symPrecKey(sym)
			pl.level[key] = lvl
			pl.assoc[key] = tier.Assoc
		}
	}
	return pl
}

func symPrecKey(sym Symbol) string {
	if sym.IsLiteral {
		return "lit:" + sym.Name
	}
	return "id:" + sym.Name
}

func (pl precLookup) precSym(prec string) (int, PrecAssoc, bool) {
	if len(prec) >= 2 && prec[0] == '\'' && prec[len(prec)-1] == '\'' {
		key := "lit:" + prec[1:len(prec)-1]
		if lvl, ok := pl.level[key]; ok {
			return lvl, pl.assoc[key], true
		}
		return 0, "", false
	}
	if lvl, ok := pl.level["id:"+prec]; ok {
		return lvl, pl.assoc["id:"+prec], true
	}
	if lvl, ok := pl.level["lit:"+prec]; ok {
		return lvl, pl.assoc["lit:"+prec], true
	}
	return 0, "", false
}

func (pl precLookup) altPrec(alt Alternative) (int, PrecAssoc, bool) {
	if alt.Prec != "" {
		return pl.precSym(alt.Prec)
	}
	// Bison default rule precedence is the precedence of the last terminal in the RHS.
	for i := len(alt.Symbols) - 1; i >= 0; i-- {
		key := symPrecKey(alt.Symbols[i])
		if lvl, ok := pl.level[key]; ok {
			return lvl, pl.assoc[key], true
		}
	}
	return 0, "", false
}

// firstShiftTokens resolves the set of leading terminal symbols reachable at
// the start of sym. Returns false if sym can derive epsilon (empty alternative)
// or loops without reaching a terminal, because an unresolved leading symbol's
// Bison shift precedence cannot be verified.
func firstShiftTokens(g *Grammar, sym Symbol) ([]Symbol, bool) {
	if isSingleTokenSymbol(g, sym) {
		return []Symbol{sym}, true
	}
	var out []Symbol
	seenTok := map[string]bool{}
	var walk func(s Symbol, active map[string]bool) bool
	walk = func(s Symbol, active map[string]bool) bool {
		if isSingleTokenSymbol(g, s) {
			k := symPrecKey(s)
			if !seenTok[k] {
				seenTok[k] = true
				out = append(out, s)
			}
			return true
		}
		p := g.ByName[s.Name]
		if p == nil || len(p.Alternatives) == 0 || active[s.Name] {
			return false
		}
		active[s.Name] = true
		defer delete(active, s.Name)
		for _, alt := range p.Alternatives {
			if len(alt.Symbols) == 0 {
				return false
			}
			if !walk(alt.Symbols[0], active) {
				return false
			}
		}
		return true
	}
	if !walk(sym, map[string]bool{}) || len(out) == 0 {
		return nil, false
	}
	return out, true
}

// shiftTokensMatchRulePrec verifies that every leading shift terminal of sym
// has declared Bison precedence matching (ruleLvl, ruleAssoc).
func shiftTokensMatchRulePrec(g *Grammar, pl precLookup, sym Symbol, ruleLvl int, ruleAssoc PrecAssoc) bool {
	toks, ok := firstShiftTokens(g, sym)
	if !ok || len(toks) == 0 {
		return false
	}
	for _, tok := range toks {
		sLvl, sAssoc, sOK := pl.tokenPrec(tok)
		if !sOK || sLvl != ruleLvl || sAssoc != ruleAssoc {
			return false
		}
	}
	return true
}

func (pl precLookup) tokenPrec(sym Symbol) (int, PrecAssoc, bool) {
	key := symPrecKey(sym)
	if lvl, ok := pl.level[key]; ok {
		return lvl, pl.assoc[key], true
	}
	return 0, "", false
}

// lowerMutualBinarySCCs detects the two supported mutual binary-operator SCC
// shapes across the reachable closure of g and rewrites them mechanically into
// acyclic rules on a cloned grammar:
//  1. Unbracketed stratified binary-operator SCCs (e.g. select_clause <-> simple_select)
//  2. Bracketed vs unbracketed JOIN SCCs (e.g. table_ref <-> joined_table)
//
// Any unsupported multi-rule zero-progress SCC is left untouched so
// detectIndirectLeftRecursion reports its exact cycle chain.
func lowerMutualBinarySCCs(g *Grammar, roots []string) (*Grammar, []LoweredSCCRef) {
	reachable, inClosure := computeClosure(g, roots)
	nullable := computeNullable(reachable, inClosure)

	// Build left-corner adjacency graph over reachable rules.
	adj := map[string][]string{}
	for _, p := range reachable {
		seen := map[string]bool{}
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if sym.IsLiteral || !inClosure[sym.Name] {
					break
				}
				if !seen[sym.Name] {
					seen[sym.Name] = true
					adj[p.Name] = append(adj[p.Name], sym.Name)
				}
				if !nullable[sym.Name] {
					break
				}
			}
		}
		sort.Strings(adj[p.Name])
	}

	// Tarjan SCC on left-corner graph.
	var (
		index   = 0
		indices = map[string]int{}
		lowlink = map[string]int{}
		onStack = map[string]bool{}
		stack   []string
		sccs    [][]string
	)
	var strongConnect func(v string)
	strongConnect = func(v string) {
		index++
		indices[v] = index
		lowlink[v] = index
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}
		if lowlink[v] == indices[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) >= 2 {
				sort.Strings(comp)
				sccs = append(sccs, comp)
			}
		}
	}
	for _, p := range reachable {
		if indices[p.Name] == 0 {
			strongConnect(p.Name)
		}
	}

	if len(sccs) == 0 {
		return g, nil
	}

	pl := buildPrecLookup(g)
	cloned := cloneGrammar(g)
	var lowered []LoweredSCCRef

	for _, comp := range sccs {
		if len(comp) != 2 {
			continue
		}
		a, b := comp[0], comp[1]
		if tryLowerStratifiedBinarySCC(cloned, pl, a, b) {
			lowered = append(lowered, LoweredSCCRef{Rules: []string{a, b}, Kind: "stratified-binary"})
			continue
		}
		if tryLowerStratifiedBinarySCC(cloned, pl, b, a) {
			lowered = append(lowered, LoweredSCCRef{Rules: []string{a, b}, Kind: "stratified-binary"})
			continue
		}
		if tryLowerBracketedJoinSCC(cloned, pl, a, b) {
			lowered = append(lowered, LoweredSCCRef{Rules: []string{a, b}, Kind: "bracketed-join"})
			continue
		}
		if tryLowerBracketedJoinSCC(cloned, pl, b, a) {
			lowered = append(lowered, LoweredSCCRef{Rules: []string{a, b}, Kind: "bracketed-join"})
			continue
		}
	}

	sort.Slice(lowered, func(i, j int) bool {
		return lowered[i].Rules[0] < lowered[j].Rules[0]
	})
	return cloned, lowered
}

func grammarUsesName(g *Grammar, name string) bool {
	if g.ByName[name] != nil {
		return true
	}
	for _, td := range g.Tokens {
		if td.Name == name {
			return true
		}
	}
	for _, tier := range g.Precedence {
		for _, sym := range tier.Symbols {
			if !sym.IsLiteral && sym.Name == name {
				return true
			}
		}
	}
	for _, sym := range g.TokenAliases {
		if !sym.IsLiteral && sym.Name == name {
			return true
		}
	}
	for _, p := range g.Productions {
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if !sym.IsLiteral && sym.Name == name {
					return true
				}
			}
		}
	}
	return false
}

func reserveSynthProd(g *Grammar, name string, line int) string {
	orig := name
	for i := 2; grammarUsesName(g, name); i++ {
		name = fmt.Sprintf("%s_%d", orig, i)
	}
	p := &Production{Name: name, Line: line}
	g.Productions = append(g.Productions, p)
	g.ByName[name] = p
	return name
}

func setSynthProdAlts(g *Grammar, name string, alts []Alternative) {
	if p := g.ByName[name]; p != nil {
		p.Alternatives = alts
	}
}

func addSynthProd(g *Grammar, name string, line int, alts []Alternative) string {
	actual := reserveSynthProd(g, name, line)
	setSynthProdAlts(g, actual, alts)
	return actual
}

// tryLowerStratifiedBinarySCC checks whether (outer, inner) matches:
//
//	outer -> inner | outerBase...   (none of outerBase left-corner into {outer,inner})
//	inner -> innerBase... | outer <op...> outer   (every binary op has %left/%right prec)
//
// and rewrites them into acyclic stratified EBNF precedence tiers.
func tryLowerStratifiedBinarySCC(g *Grammar, pl precLookup, outerName, innerName string) bool {
	outer := g.ByName[outerName]
	inner := g.ByName[innerName]
	if outer == nil || inner == nil {
		return false
	}

	hasInnerDeleg := false
	var outerBase []Alternative
	for _, alt := range outer.Alternatives {
		if len(alt.Symbols) == 1 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == innerName {
			hasInnerDeleg = true
			continue
		}
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && (alt.Symbols[0].Name == outerName || alt.Symbols[0].Name == innerName) {
			return false
		}
		outerBase = append(outerBase, alt)
	}
	if !hasInnerDeleg {
		return false
	}

	type binArm struct {
		mid   []Symbol
		level int
		assoc PrecAssoc
		line  int
	}
	var innerBase []Alternative
	var binArms []binArm
	for _, alt := range inner.Alternatives {
		if len(alt.Symbols) >= 3 &&
			!alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == outerName &&
			!alt.Symbols[len(alt.Symbols)-1].IsLiteral && alt.Symbols[len(alt.Symbols)-1].Name == outerName {
			mid := alt.Symbols[1 : len(alt.Symbols)-1]
			// Mid must not reference outer or inner, and must have a %left/%right precedence.
			for _, s := range mid {
				if !s.IsLiteral && (s.Name == outerName || s.Name == innerName) {
					return false
				}
			}
			lvl, assoc, ok := bisonRulePrec(g, pl, alt)
			if !ok || (assoc != PrecLeft && assoc != PrecRight) {
				return false
			}
			if !shiftTokensMatchRulePrec(g, pl, mid[0], lvl, assoc) {
				return false
			}
			binArms = append(binArms, binArm{mid: mid, level: lvl, assoc: assoc, line: alt.Line})
			continue
		}
		// Non-binary alternatives must not start with outer or inner.
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && (alt.Symbols[0].Name == outerName || alt.Symbols[0].Name == innerName) {
			return false
		}
		innerBase = append(innerBase, alt)
	}
	if len(binArms) == 0 || (len(innerBase) == 0 && len(outerBase) == 0) {
		return false
	}

	// Group binary arms by precedence level (highest to lowest).
	levelSet := map[int]bool{}
	var levels []int
	for _, arm := range binArms {
		if !levelSet[arm.level] {
			levelSet[arm.level] = true
			levels = append(levels, arm.level)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(levels))) // highest binding first

	// Synthesize inner base and outer atom.
	innerBaseName := addSynthProd(g, innerName+"__base", inner.Line, innerBase)
	atomAlts := make([]Alternative, 0, 1+len(outerBase))
	atomAlts = append(atomAlts, Alternative{
		Symbols: []Symbol{{Name: innerBaseName}},
		Line:    outer.Line,
	})
	atomAlts = append(atomAlts, outerBase...)
	atomName := addSynthProd(g, outerName+"__atom", outer.Line, atomAlts)

	// Build stratified precedence tiers from tightest to loosest.
	prevName := atomName
	tierNames := make([]string, len(levels))
	tailNames := make([]string, len(levels))
	prevNames := make([]string, len(levels))

	for ti, lvl := range levels {
		var arms []binArm
		var assoc PrecAssoc
		for _, arm := range binArms {
			if arm.level == lvl {
				arms = append(arms, arm)
				assoc = arm.assoc
			}
		}
		prevNames[ti] = prevName

		if assoc == PrecRight {
			actualTier := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d", outerName, ti), outer.Line)
			tierAlts := make([]Alternative, 0, len(arms)+1)
			for _, arm := range arms {
				syms := make([]Symbol, 0, 1+len(arm.mid)+1)
				syms = append(syms, Symbol{Name: prevName})
				syms = append(syms, arm.mid...)
				syms = append(syms, Symbol{Name: actualTier})
				tierAlts = append(tierAlts, Alternative{Symbols: syms, Line: arm.line})
			}
			tierAlts = append(tierAlts, Alternative{Symbols: []Symbol{{Name: prevName}}, Line: outer.Line})
			setSynthProdAlts(g, actualTier, tierAlts)
			tierNames[ti] = actualTier
			prevName = actualTier
			continue
		}

		// %left: consuming right-recursive tail list (prev step_seq | prev).
		stepAlts := make([]Alternative, 0, len(arms))
		for _, arm := range arms {
			syms := make([]Symbol, 0, len(arm.mid)+1)
			syms = append(syms, arm.mid...)
			syms = append(syms, Symbol{Name: prevName})
			stepAlts = append(stepAlts, Alternative{Symbols: syms, Line: arm.line})
		}
		stepName := addSynthProd(g, fmt.Sprintf("%s__tier_%d_step", outerName, ti), outer.Line, stepAlts)
		actualTail := reserveSynthProd(g, fmt.Sprintf("%s__tier_%d_tail", outerName, ti), outer.Line)
		tailAlts := []Alternative{
			{Symbols: []Symbol{{Name: stepName}, {Name: actualTail}}, Line: outer.Line},
			{Symbols: []Symbol{{Name: stepName}}, Line: outer.Line},
		}
		setSynthProdAlts(g, actualTail, tailAlts)
		tailNames[ti] = actualTail

		tierAlts := []Alternative{
			{Symbols: []Symbol{{Name: prevName}, {Name: actualTail}}, Line: outer.Line},
			{Symbols: []Symbol{{Name: prevName}}, Line: outer.Line},
		}
		actualTier := addSynthProd(g, fmt.Sprintf("%s__tier_%d", outerName, ti), outer.Line, tierAlts)
		tierNames[ti] = actualTier
		prevName = actualTier
	}

	// outer delegates to the loosest tier.
	outer.Alternatives = []Alternative{
		{Symbols: []Symbol{{Name: prevName}}, Line: outer.Line},
	}

	// inner matches innerBase OR any compound expression having at least one operator.
	innerAlts := []Alternative{
		{Symbols: []Symbol{{Name: innerBaseName}}, Line: inner.Line},
	}
	for ti := len(levels) - 1; ti >= 0; ti-- {
		if tailNames[ti] != "" {
			innerAlts = append(innerAlts, Alternative{
				Symbols: []Symbol{{Name: prevNames[ti]}, {Name: tailNames[ti]}},
				Line:    inner.Line,
			})
		} else {
			for _, arm := range binArms {
				if arm.level == levels[ti] {
					syms := make([]Symbol, 0, 1+len(arm.mid)+1)
					syms = append(syms, Symbol{Name: prevNames[ti]})
					syms = append(syms, arm.mid...)
					syms = append(syms, Symbol{Name: tierNames[ti]})
					innerAlts = append(innerAlts, Alternative{Symbols: syms, Line: arm.line})
				}
			}
		}
	}
	inner.Alternatives = innerAlts
	return true
}

// tryLowerBracketedJoinSCC checks whether (outer, inner) matches a mutual
// join-style SCC (PostgreSQL table_ref <-> joined_table, MySQL
// table_reference <-> joined_table, and synthetic equivalents):
//
//	outer -> inner | outerBase...        (outerBase do not start with outer/inner)
//	inner -> innerBase...                (start with consuming terminal, e.g. '(' inner ')')
//	       | outer <op...> outer         (unbracketed: left-reducing -> RHS narrowed to outer__atom;
//	                                      or right-shifting lower-prec -> outer right-recursive wrapper)
//	       | outer <op...> outer <qual>  (bracketed: RHS keeps recursive qualified outer)
//	       | outer <postfix...>          (pure postfix without a second outer/inner, e.g. NATURAL JOIN table_factor)
func tryLowerBracketedJoinSCC(g *Grammar, pl precLookup, outerName, innerName string) bool {
	outer := g.ByName[outerName]
	inner := g.ByName[innerName]
	if outer == nil || inner == nil {
		return false
	}

	hasInnerDeleg := false
	var outerBase []Alternative
	for _, alt := range outer.Alternatives {
		if len(alt.Symbols) == 1 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == innerName {
			hasInnerDeleg = true
			continue
		}
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && (alt.Symbols[0].Name == outerName || alt.Symbols[0].Name == innerName) {
			return false
		}
		outerBase = append(outerBase, alt)
	}
	if !hasInnerDeleg || len(outerBase) == 0 {
		return false
	}

	type joinArmKind int
	const (
		joinArmBracketed joinArmKind = iota
		joinArmUnbracketedLeft
		joinArmUnbracketedRight
		joinArmPostfix
	)
	type joinArm struct {
		kind     joinArmKind
		alt      Alternative
		opSyms   []Symbol
		trailing []Symbol
		opToks   []Symbol
		qualToks []Symbol
		line     int
	}
	var innerBase []Alternative
	var joinArms []joinArm

	for _, alt := range inner.Alternatives {
		if len(alt.Symbols) > 0 && !alt.Symbols[0].IsLiteral && alt.Symbols[0].Name == outerName {
			// Find the next occurrence of outerName in alt.Symbols[1:].
			rhsIdx := -1
			for i := 1; i < len(alt.Symbols); i++ {
				if !alt.Symbols[i].IsLiteral && alt.Symbols[i].Name == outerName {
					rhsIdx = i
					break
				}
			}
			if rhsIdx == 1 {
				return false
			}
			if rhsIdx == -1 {
				// Pure postfix arm: `outer <opSuffix...>` with no inner/outer reference.
				if len(alt.Symbols) < 2 {
					return false
				}
				opSuffix := alt.Symbols[1:]
				for _, s := range opSuffix {
					if !s.IsLiteral && (s.Name == outerName || s.Name == innerName) {
						return false
					}
				}
				joinArms = append(joinArms, joinArm{
					kind:   joinArmPostfix,
					alt:    alt,
					opSyms: opSuffix,
					line:   alt.Line,
				})
				continue
			}
			opSyms := alt.Symbols[1:rhsIdx]
			trailing := alt.Symbols[rhsIdx+1:]
			// Op prefix and trailing clause must not reference outer/inner.
			for _, s := range opSyms {
				if !s.IsLiteral && (s.Name == outerName || s.Name == innerName) {
					return false
				}
			}
			for _, s := range trailing {
				if !s.IsLiteral && (s.Name == outerName || s.Name == innerName) {
					return false
				}
			}
			kind := joinArmBracketed
			if len(trailing) == 0 {
				kind = joinArmUnbracketedLeft // provisionally; classified below
			}
			joinArms = append(joinArms, joinArm{
				kind:     kind,
				alt:      alt,
				opSyms:   opSyms,
				trailing: trailing,
				line:     alt.Line,
			})
			continue
		}
		// Non-left-corner arm of inner (e.g. '(' joined_table ')'): must start with a consuming token/literal
		// and not with outer or inner.
		if len(alt.Symbols) == 0 {
			return false
		}
		if !alt.Symbols[0].IsLiteral && (alt.Symbols[0].Name == outerName || alt.Symbols[0].Name == innerName) {
			return false
		}
		innerBase = append(innerBase, alt)
	}

	hasBracketed := false
	for i := range joinArms {
		toks, ok := firstShiftTokens(g, joinArms[i].opSyms[0])
		if !ok || len(toks) == 0 {
			return false
		}
		joinArms[i].opToks = toks
		if joinArms[i].kind == joinArmBracketed {
			hasBracketed = true
			qToks, qOK := firstShiftTokens(g, joinArms[i].trailing[0])
			if !qOK || len(qToks) == 0 {
				return false
			}
			joinArms[i].qualToks = qToks
		}
	}
	if len(joinArms) == 0 || !hasBracketed {
		return false
	}

	// Collect all operator shift tokens and all bracketed trailing qualifier shift
	// tokens across the SCC.
	var allOpShiftToks []Symbol
	var allQualShiftToks []Symbol
	bracketedOpKeys := map[string]bool{}
	for _, arm := range joinArms {
		allOpShiftToks = append(allOpShiftToks, arm.opToks...)
		if arm.kind == joinArmBracketed {
			allQualShiftToks = append(allQualShiftToks, arm.qualToks...)
			for _, tok := range arm.opToks {
				bracketedOpKeys[symPrecKey(tok)] = true
			}
		}
	}

	// Verify bracketed arms: if two bracketed arms share any leading operator
	// shift token (e.g. inner_join_type + ON vs inner_join_type + USING), their
	// trailing qualifier first shift tokens must be mutually disjoint.
	for i := 0; i < len(joinArms); i++ {
		if joinArms[i].kind != joinArmBracketed {
			continue
		}
		opSetI := map[string]bool{}
		for _, tok := range joinArms[i].opToks {
			opSetI[symPrecKey(tok)] = true
		}
		qualSetI := map[string]bool{}
		for _, tok := range joinArms[i].qualToks {
			qualSetI[symPrecKey(tok)] = true
		}
		for j := i + 1; j < len(joinArms); j++ {
			if joinArms[j].kind != joinArmBracketed {
				continue
			}
			sharesOp := false
			for _, tok := range joinArms[j].opToks {
				if opSetI[symPrecKey(tok)] {
					sharesOp = true
					break
				}
			}
			if !sharesOp {
				continue
			}
			for _, tok := range joinArms[j].qualToks {
				if qualSetI[symPrecKey(tok)] {
					return false
				}
			}
		}
	}

	// Verify postfix arms have leading shift tokens disjoint from all other arms.
	for i := 0; i < len(joinArms); i++ {
		if joinArms[i].kind != joinArmPostfix {
			continue
		}
		postSet := map[string]bool{}
		for _, tok := range joinArms[i].opToks {
			postSet[symPrecKey(tok)] = true
		}
		for j := 0; j < len(joinArms); j++ {
			if i == j {
				continue
			}
			for _, tok := range joinArms[j].opToks {
				if postSet[symPrecKey(tok)] {
					return false
				}
			}
		}
	}

	// Classify each unbracketed binary arm as either:
	//  - Left-reducing (PostgreSQL CROSS/NATURAL JOIN): disjoint from bracketed
	//    leading shift tokens, %left rule prec matching its shift tokens, and >=
	//    every SCC arm's leading shift token (with %left on ties).
	//  - Right-shifting (MySQL %prec CONDITIONLESS_JOIN): rule prec strictly
	//    lower than EVERY SCC arm's leading shift token AND EVERY bracketed arm's
	//    trailing qualifier shift token.
	hasRightUnbracketed := false
	for i := range joinArms {
		if joinArms[i].kind != joinArmUnbracketedLeft {
			continue
		}
		arm := joinArms[i]
		ruleLvl, ruleAssoc, ok := bisonRulePrec(g, pl, arm.alt)
		if !ok {
			return false
		}

		// Try left-reducing classification first.
		disjointFromBracketed := true
		for _, tok := range arm.opToks {
			if bracketedOpKeys[symPrecKey(tok)] {
				disjointFromBracketed = false
				break
			}
		}
		isLeftReducing := disjointFromBracketed &&
			ruleAssoc == PrecLeft &&
			shiftTokensMatchRulePrec(g, pl, arm.opSyms[0], ruleLvl, PrecLeft)
		if isLeftReducing {
			for _, tok := range allOpShiftToks {
				sLvl, sAssoc, sOK := pl.tokenPrec(tok)
				if !sOK || sLvl > ruleLvl || (sLvl == ruleLvl && sAssoc != PrecLeft) {
					isLeftReducing = false
					break
				}
			}
		}
		if isLeftReducing {
			joinArms[i].kind = joinArmUnbracketedLeft
			continue
		}

		// Try right-shifting classification.
		isRightShifting := true
		for _, tok := range allOpShiftToks {
			sLvl, _, sOK := pl.tokenPrec(tok)
			if !sOK || ruleLvl >= sLvl {
				isRightShifting = false
				break
			}
		}
		if isRightShifting {
			for _, tok := range allQualShiftToks {
				qLvl, _, qOK := pl.tokenPrec(tok)
				if !qOK || ruleLvl >= qLvl {
					isRightShifting = false
					break
				}
			}
		}
		if isRightShifting {
			joinArms[i].kind = joinArmUnbracketedRight
			hasRightUnbracketed = true
			continue
		}
		return false
	}

	// Build outer__atom = outerBase | innerBase.
	atomAlts := make([]Alternative, 0, len(outerBase)+len(innerBase))
	atomAlts = append(atomAlts, outerBase...)
	atomAlts = append(atomAlts, innerBase...)
	atomName := addSynthProd(g, outerName+"__atom", outer.Line, atomAlts)

	// When right-shifting unbracketed arms are present, split qualified/postfix
	// joins into `outer__qual` (which never ends with a bare right-shifting
	// conditionless join) and wrap `outer` in the right-recursive conditionless
	// join layer so Bison's syntax-level right-deep nesting is exact.
	rhsTarget := outerName
	qualName := ""
	if hasRightUnbracketed {
		qualName = reserveSynthProd(g, outerName+"__qual", outer.Line)
		rhsTarget = qualName
	}

	// Build join tails for bracketed, left-reducing unbracketed, and postfix arms.
	tailStepAlts := make([]Alternative, 0, len(joinArms))
	var rightArms []joinArm
	for _, arm := range joinArms {
		switch arm.kind {
		case joinArmUnbracketedRight:
			rightArms = append(rightArms, arm)
		case joinArmUnbracketedLeft:
			syms := make([]Symbol, 0, len(arm.opSyms)+1)
			syms = append(syms, arm.opSyms...)
			syms = append(syms, Symbol{Name: atomName})
			tailStepAlts = append(tailStepAlts, Alternative{Symbols: syms, Line: arm.line})
		case joinArmBracketed:
			syms := make([]Symbol, 0, len(arm.opSyms)+1+len(arm.trailing))
			syms = append(syms, arm.opSyms...)
			syms = append(syms, Symbol{Name: rhsTarget})
			syms = append(syms, arm.trailing...)
			tailStepAlts = append(tailStepAlts, Alternative{Symbols: syms, Line: arm.line})
		case joinArmPostfix:
			syms := append([]Symbol(nil), arm.opSyms...)
			tailStepAlts = append(tailStepAlts, Alternative{Symbols: syms, Line: arm.line})
		}
	}
	tailStepName := addSynthProd(g, outerName+"__join_tail", inner.Line, tailStepAlts)
	actualSeq := reserveSynthProd(g, outerName+"__join_seq", inner.Line)
	tailSeqAlts := []Alternative{
		{Symbols: []Symbol{{Name: tailStepName}, {Name: actualSeq}}, Line: inner.Line},
		{Symbols: []Symbol{{Name: tailStepName}}, Line: inner.Line},
	}
	setSynthProdAlts(g, actualSeq, tailSeqAlts)

	if !hasRightUnbracketed {
		// outer = atom join_seq | atom
		outer.Alternatives = []Alternative{
			{Symbols: []Symbol{{Name: atomName}, {Name: actualSeq}}, Line: outer.Line},
			{Symbols: []Symbol{{Name: atomName}}, Line: outer.Line},
		}

		// inner = innerBase... | atom join_seq
		innerAlts := make([]Alternative, 0, len(innerBase)+1)
		innerAlts = append(innerAlts, innerBase...)
		innerAlts = append(innerAlts, Alternative{
			Symbols: []Symbol{{Name: atomName}, {Name: actualSeq}},
			Line:    inner.Line,
		})
		inner.Alternatives = innerAlts
		return true
	}

	// outer__qual = atom join_seq | atom
	setSynthProdAlts(g, qualName, []Alternative{
		{Symbols: []Symbol{{Name: atomName}, {Name: actualSeq}}, Line: outer.Line},
		{Symbols: []Symbol{{Name: atomName}}, Line: outer.Line},
	})

	// outer = (outer__qual rightOp outer)... | outer__qual
	outerAlts := make([]Alternative, 0, len(rightArms)+1)
	for _, ra := range rightArms {
		syms := make([]Symbol, 0, 1+len(ra.opSyms)+1)
		syms = append(syms, Symbol{Name: qualName})
		syms = append(syms, ra.opSyms...)
		syms = append(syms, Symbol{Name: outerName})
		outerAlts = append(outerAlts, Alternative{Symbols: syms, Line: ra.line})
	}
	outerAlts = append(outerAlts, Alternative{Symbols: []Symbol{{Name: qualName}}, Line: outer.Line})
	outer.Alternatives = outerAlts

	// inner = innerBase... | (outer__qual rightOp outer)... | atom join_seq
	innerAlts := make([]Alternative, 0, len(innerBase)+len(rightArms)+1)
	innerAlts = append(innerAlts, innerBase...)
	for _, ra := range rightArms {
		syms := make([]Symbol, 0, 1+len(ra.opSyms)+1)
		syms = append(syms, Symbol{Name: qualName})
		syms = append(syms, ra.opSyms...)
		syms = append(syms, Symbol{Name: outerName})
		innerAlts = append(innerAlts, Alternative{Symbols: syms, Line: ra.line})
	}
	innerAlts = append(innerAlts, Alternative{
		Symbols: []Symbol{{Name: atomName}, {Name: actualSeq}},
		Line:    inner.Line,
	})
	inner.Alternatives = innerAlts
	return true
}
