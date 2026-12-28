package lemonimport

import (
	"slices"
	"sync"
)

type exprAlias struct {
	name   string
	pos    Pos
	cut    exprCutKey
	short  bool
	suffix RHSSymbol
}

type exprAliasTail struct {
	helper     string
	required   bool
	firstLevel int // stop before the binary separator, or zero for a dedicated marker
	cut        exprCutKey
	second     RHSSymbol
	suffix     RHSSymbol
	pos        Pos
}

type exprAliasSet struct {
	byName       map[string]*exprAlias
	byLead       map[string][]exprAliasTail
	leadOrder    []string
	suffixes     map[string]bool
	markerLevels map[string]int
}

// collectExprAliases recognizes operators whose helper is a terminal or a pair
// of terminals. A suffix is required unless a short form exists at the same
// reduction precedence. The original LR model supplies the evidence
// for removing the helper reduction and committing to the suffix.
func collectExprAliases(g *Grammar, expr *Production, arms []classifiedExprArm, pl precLookup) (exprAliasSet, error) {
	var aliases []*exprAlias
	byName := map[string]*exprAlias{}
	for _, arm := range arms {
		if arm.kind != armInfix {
			continue
		}
		op := arm.opSyms[0]
		if _, ok := expandTerminalMembers(g, op); ok {
			continue
		}
		if arm.alt.Prec == "" || arm.redLvl == 0 || arm.redAssoc == PrecNonAssoc {
			return exprAliasSet{}, newSourceError(op.Pos, "nonterminal infix operator %s in %s requires explicit left or right rule precedence", op.Name, expr.Name)
		}
		cut := exprCutKey{lvl: arm.redLvl, assoc: arm.redAssoc}
		alias := byName[op.Name]
		if alias == nil {
			alias = &exprAlias{name: op.Name, pos: op.Pos, cut: cut}
			byName[op.Name] = alias
			aliases = append(aliases, alias)
		}
		if alias.cut != cut {
			return exprAliasSet{}, newSourceError(op.Pos, "short and suffix-bearing forms of nonterminal infix operator %s require the same rule precedence", op.Name)
		}
		switch {
		case len(arm.opSyms) == 1 && !alias.short:
			alias.short = true
		case len(arm.opSyms) == 3 && isSingleExprSelf(arm.opSyms[1], expr.Name) && alias.suffix.Name == "":
			suffix := arm.opSyms[2]
			members, terminal := expandTerminalMembers(g, suffix)
			if !terminal || len(members) != 1 {
				return exprAliasSet{}, newSourceError(suffix.Pos, "nonterminal infix operator %s requires a single terminal suffix marker", op.Name)
			}
			alias.suffix = RHSSymbol{Name: members[0], Pos: suffix.Pos}
		default:
			return exprAliasSet{}, newSourceError(op.Pos, "nonterminal infix operator %s has an unsupported expression tail", op.Name)
		}
	}

	byLead := map[string][]exprAliasTail{}
	var leadOrder []string
	suffixes := map[string]bool{}
	shared := map[string]int{}
	for _, alias := range aliases {
		if !alias.short {
			level, err := mandatoryMarkerLevel(g, pl, arms, alias)
			if err != nil {
				return exprAliasSet{}, err
			}
			if level > 0 {
				shared[alias.suffix.Name] = level
			}
		}
	}
	for _, alias := range aliases {
		if alias.short && shared[alias.suffix.Name] != 0 {
			return exprAliasSet{}, newSourceError(alias.suffix.Pos, "optional suffix marker %s cannot also be a binary operator", alias.suffix.Name)
		}
		if alias.suffix.Name != "" {
			suffixes[alias.suffix.Name] = true
		}
		for _, alt := range g.ByName[alias.name].Alternatives {
			pos := Pos{File: g.Filename, Line: alt.Line, Col: alt.Col}
			if len(alt.Symbols) < 1 || len(alt.Symbols) > 2 || alt.Prec != "" {
				return exprAliasSet{}, newSourceError(pos, "nonterminal infix operator %s requires one- or two-terminal helper alternatives without precedence annotations", alias.name)
			}
			leads, terminal := expandTerminalMembers(g, alt.Symbols[0])
			if !terminal {
				return exprAliasSet{}, newSourceError(pos, "nonterminal infix operator %s requires terminal helper symbols", alias.name)
			}
			tail := exprAliasTail{helper: alias.name, required: !alias.short, firstLevel: shared[alias.suffix.Name], cut: alias.cut, suffix: alias.suffix, pos: pos}
			if len(alt.Symbols) == 2 {
				second := alt.Symbols[1]
				if _, terminal := expandTerminalMembers(g, second); !terminal {
					return exprAliasSet{}, newSourceError(second.Pos, "nonterminal infix operator %s requires terminal helper symbols", alias.name)
				}
				tail.second = second
			}
			for _, lead := range uniqueTokensInOrder(leads) {
				if len(byLead[lead]) == 0 {
					leadOrder = append(leadOrder, lead)
				}
				byLead[lead] = append(byLead[lead], tail)
			}
		}
	}
	return exprAliasSet{byName: byName, byLead: byLead, leadOrder: leadOrder, suffixes: suffixes, markerLevels: shared}, nil
}

func validateExprAliases(expr string, aliases exprAliasSet, roots []string, models map[string]*lrModel, provedReduction func(lrRule) bool) error {
	if len(aliases.byName) == 0 {
		return nil
	}
	// All roots share the same emitted expression. A fallback overlap
	// in one caller requires proof for every helper and root, including
	// those without that fallback. Only pay for it on the first overlap.
	priority := sync.OnceValue(func() bool {
		for _, root := range roots {
			lr := models[root]
			if lr != nil && len(lr.ruleIndex[expr]) > 0 && !hasAliasPriority(expr, aliases.leadOrder, aliases.byName, provedReduction, lr) {
				return false
			}
		}
		return true
	})
	for _, root := range roots {
		lr := models[root]
		if lr == nil || len(lr.ruleIndex[expr]) == 0 {
			continue
		}
		if err := validateAliasCallers(expr, aliases.leadOrder, priority, lr); err != nil {
			return err
		}
		if err := validateLRAliases(expr, aliases.byName, aliases.suffixes, aliases.markerLevels, lr); err != nil {
			return err
		}
	}
	return nil
}

// The middle expression has no completed helper rule to reduce yet.
// A dedicated marker stops a full expression. A shared marker needs a
// cutoff that removes only that operator and weaker binary continuations
// which would shift the marker into their own right operand.
func mandatoryMarkerLevel(g *Grammar, pl precLookup, arms []classifiedExprArm, alias *exprAlias) (int, error) {
	marker := alias.suffix.Name
	level := 0
	for _, arm := range arms {
		if arm.kind != armInfix {
			continue
		}
		members, terminal := expandTerminalMembers(g, arm.opSyms[0])
		if !terminal || !slices.Contains(members, marker) {
			continue
		}
		lvl, assoc, ok := pl.tokenPrec(marker)
		if !ok || assoc != PrecLeft || lvl >= alias.cut.lvl || len(members) != 1 || len(arm.opSyms) != 1 || arm.redLvl != lvl {
			return 0, newSourceError(alias.suffix.Pos, "shared suffix marker %s requires a lower-precedence left-associative binary operator", marker)
		}
		level = lvl
	}
	return level, nil
}

// A cutoff must not hide a peer, a weaker postfix or a helper whose
// reduction precedence differs from its lead. A weaker plain binary
// would shift the marker into its own right operand and cannot close here.
func checkMarkerCut(marker string, level int, infixes []exprExpandedInfix, postfixes []exprExpandedPostfix, leads []string, pl precLookup, pos Pos) error {
	for _, op := range infixes {
		if op.leadTok == marker || op.shiftLvl > level {
			continue
		}
		if op.shiftLvl == level || len(op.tailMid) != 0 || op.redLvl != op.shiftLvl {
			return newSourceError(op.pos, "operator %s conflicts with shared suffix marker %s", op.leadTok, marker)
		}
	}
	for _, op := range postfixes {
		if op.shiftLvl <= level {
			return newSourceError(op.pos, "postfix %s conflicts with shared suffix marker %s", op.leadTok, marker)
		}
	}
	for _, lead := range leads {
		if pl.level[lead] <= level {
			return newSourceError(pos, "helper lead %s must bind above shared suffix marker %s", lead, marker)
		}
	}
	return nil
}

// A lead must belong to the expression even when it could fall back to
// another terminal. Follow nullable continuations through enclosing rules.
func validateAliasCallers(expr string, leads []string, priority func() bool, lr *lrModel) error {
	overlaps := func(next lrSym, lead int) bool {
		if startsOn(lr, next, lead) {
			return true
		}
		for t := lr.fallbackNext[lead]; t >= 0; t = lr.fallbackNext[t] {
			if !startsOn(lr, next, t) {
				continue
			}
			return !priority()
		}
		return false
	}
	return walkExprCallerContinuations(expr, lr, func(r lrRule, _, nextDot int) error {
		next := lr.syms[r.rhs[nextDot]]
		for _, lead := range leads {
			if t, ok := lr.termIndex[lead]; ok && overlaps(next, t) {
				return newSourceError(r.lhsPos, "caller %s of expr %s overlaps nonterminal infix operator lead %s", r.lhs, expr, lead)
			}
		}
		return nil
	})
}

// Visit positions that can begin immediately after an expression, including
// positions in enclosing callers reached through nullable rule endings.
func walkExprCallerContinuations(expr string, lr *lrModel, visit func(lrRule, int, int) error) error {
	queue := []int{lr.ntIndex[expr]}
	seen := map[int]bool{queue[0]: true}
	for len(queue) != 0 {
		child := queue[0]
		queue = queue[1:]
		for _, r := range lr.rules[1:] {
			for i, sid := range r.rhs {
				sym := lr.syms[sid]
				if sym.kind != lrSymNT || sym.ntID != child || (r.lhsNT == child && r.lhs == expr && i == 0) {
					continue
				}
				nullable := true
				for nextDot := i + 1; nextDot < len(r.rhs); nextDot++ {
					if err := visit(r, i, nextDot); err != nil {
						return err
					}
					next := lr.syms[r.rhs[nextDot]]
					if next.kind != lrSymNT || !lr.nullable[next.ntID] {
						nullable = false
						break
					}
				}
				if nullable && !seen[r.lhsNT] {
					seen[r.lhsNT] = true
					queue = append(queue, r.lhsNT)
				}
			}
		}
	}
	return nil
}

// At every goto on expr the lead must shift directly into its helper,
// possibly after precedence reductions. Each such reduction shortens the
// stack and returns to another checked goto with the same lookahead.
// This also covers nullable callers without treating fallback as a shift.
func hasAliasPriority(expr string, leads []string, aliases map[string]*exprAlias, provedReduction func(lrRule) bool, lr *lrModel) bool {
	return hasOperatorPriority(expr, leads, lr, func(r lrRule, dot int) bool {
		return dot == 0 && aliases[r.lhs] != nil
	}, provedReduction)
}

func hasOperatorPriority(expr string, leads []string, lr *lrModel, owns func(lrRule, int) bool, provedReduction func(lrRule) bool) bool {
	sid := lr.symIndex["nt:"+expr]
	continuations := map[int]bool{}
	for _, edges := range lr.transitions {
		if st, ok := edges[sid]; ok {
			continuations[st] = true
		}
	}
	for _, name := range leads {
		lead, ok := lr.termIndex[name]
		if !ok {
			return false
		}
		shifted := false
		for st := range continuations {
			act := lr.effective[st][lead]
			if act.kind == actReduce {
				r := lr.rules[act.ruleID]
				if r.lhs != expr || len(r.rhs) < 2 || len(lr.reductionGotos[st][r.id]) == 0 {
					return false
				}
				continue
			}
			if act.kind == actError && provedReduction != nil && lr.termPrecAssoc[lead] == PrecNonAssoc {
				// Shared infixes and nonassociative prefixes emit a
				// local end guard for this same-tier rejection.
				if slices.ContainsFunc(lr.states[st], func(item lrItem) bool {
					r := lr.rules[item.rule]
					return r.lhs == expr && len(r.rhs) > 1 && item.dot == len(r.rhs) &&
						lr.syms[r.rhs[item.dot-1]].name == expr && r.precLevel == lr.termPrecLevel[lead] &&
						lr.reductionExpected(st, r.id, lead)
				}) {
					continue
				}
			}
			if act.kind != actShift || !lr.explicitTable[st][lead].equal(act) {
				return false
			}
			if !slices.ContainsFunc(lr.states[act.nextState], func(item lrItem) bool {
				r := lr.rules[item.rule]
				return item.dot > 0 && owns(r, item.dot-1) && slices.Contains(lr.syms[r.rhs[item.dot-1]].members, lead)
			}) {
				return false
			}
			shifted = true
		}
		if !shifted {
			return false
		}
	}
	// A caller can also share an atom prefix and shift before the
	// expression goto. Check every expected lookahead here, since the
	// competing shift need not be the lead that triggered the proof.
	for st, items := range lr.states {
		if continuations[st] {
			continue
		}
		for _, item := range items {
			r := lr.rules[item.rule]
			if r.lhs != expr || item.dot != len(r.rhs) || (provedReduction != nil && provedReduction(r)) {
				continue
			}
			for t := range lr.terms {
				if lr.reductionBlocked(st, r, t) {
					return false
				}
			}
		}
	}
	return true
}

func startsOn(lr *lrModel, sym lrSym, token int) bool {
	if sym.kind == lrSymNT {
		return lr.firstNT[sym.ntID][token]
	}
	return slices.Contains(sym.members, token)
}

func validateLRAliases(expr string, aliases map[string]*exprAlias, suffixes map[string]bool, shared map[string]int, lr *lrModel) error {
	independent := map[lrItem][]int{}
	independentTokens := make([]bool, len(lr.terms))
	markerShifts := make([][]markerWitness, len(lr.terms))
	for _, r := range lr.rules {
		for dot, sid := range r.rhs {
			sym := lr.syms[sid]
			if alias := aliases[sym.name]; sym.kind == lrSymNT && alias != nil {
				if r.lhs != expr || dot != 1 || len(r.rhs) < 3 ||
					lr.syms[r.rhs[0]].name != expr || lr.syms[r.rhs[2]].name != expr {
					return newSourceError(r.rhsPos[dot], "nonterminal infix operator %s is also used outside its expression operator position", sym.name)
				}
				if len(r.rhs) != 3 && (len(r.rhs) != 5 || lr.syms[r.rhs[4]].name != expr || alias.suffix.Name == "") {
					return newSourceError(r.rhsPos[dot], "nonterminal infix operator %s has an unsupported expression tail", sym.name)
				}
			}
			for _, member := range sym.members {
				token := lr.terms[member]
				if !suffixes[token] {
					continue
				}
				binary := shared[token] > 0 && r.lhs == expr && len(r.rhs) == 3 && dot == 1 &&
					lr.syms[r.rhs[0]].name == expr && lr.syms[r.rhs[2]].name == expr
				if lr.fallbackNext[member] >= 0 || slices.Contains(lr.fallbackNext, member) {
					return newSourceError(r.rhsPos[dot], "expression suffix marker %s cannot participate in %%fallback", token)
				}
				if binary || isAliasSuffixMarker(expr, aliases, lr, r, dot) {
					continue
				}
				if r.lhs == expr || aliases[r.lhs] != nil {
					return newSourceError(r.rhsPos[dot], "expression suffix marker %s is used outside its operator suffix in %s (root %s)", token, r.lhs, lr.root)
				}
				it := lrItem{rule: r.id, dot: dot}
				independent[it] = append(independent[it], member)
				independentTokens[member] = true
			}
		}
	}
	if len(independent) > 0 {
		if err := validateMarkerCallers(expr, aliases, lr, independentTokens); err != nil {
			return err
		}
	}
	for state, items := range lr.states {
		for _, item := range items {
			r := lr.rules[item.rule]
			for _, member := range independent[item] {
				if err := validateIndependentMarkerShift(expr, lr, state, item, member); err != nil {
					return err
				}
				markerShifts[member] = append(markerShifts[member], markerWitness{state: state, shiftItem: item})
			}
			if r.lhs != expr || len(r.rhs) < 3 {
				continue
			}
			aliasID := r.rhs[1]
			alias := aliases[lr.syms[aliasID].name]
			if alias == nil {
				continue
			}
			if item.dot == 1 {
				if err := validateLRAliasEntry(expr, alias, lr, state, aliasID); err != nil {
					return err
				}
			}
			if item.dot == 3 && len(r.rhs) == 5 {
				sid := r.rhs[3]
				target, ok := lr.transitions[state][sid]
				member := lr.syms[sid].members[0]
				if !ok || !lr.effective[state][member].equal(lrAction{kind: actShift, nextState: target}) {
					return newSourceError(r.rhsPos[3], "Lemon does not always shift suffix marker %s for operator %s", lr.terms[member], alias.name)
				}
			}
		}
	}
	for member, shifts := range markerShifts {
		if len(shifts) != 0 {
			if err := validateMarkerReductions(expr, lr, member, shifts); err != nil {
				return err
			}
		}
	}
	return nil
}

func isAliasSuffixMarker(expr string, aliases map[string]*exprAlias, lr *lrModel, r lrRule, dot int) bool {
	return r.lhs == expr && len(r.rhs) == 5 && dot == 3 &&
		aliases[lr.syms[r.rhs[1]].name] != nil && lr.syms[r.rhs[2]].name == expr &&
		lr.syms[r.rhs[4]].name == expr
}

func validateMarkerCallers(expr string, aliases map[string]*exprAlias, lr *lrModel, independentTokens []bool) error {
	return walkExprCallerContinuations(expr, lr, func(r lrRule, childDot, nextDot int) error {
		if childDot == 2 && isAliasSuffixMarker(expr, aliases, lr, r, nextDot) {
			return nil
		}
		next := lr.syms[r.rhs[nextDot]]
		for member, independent := range independentTokens {
			if independent && startsOn(lr, next, member) {
				return newSourceError(r.rhsPos[nextDot], "expression suffix marker %s is used outside its operator suffix in a continuation of %s (rule %s, root %s)", lr.terms[member], expr, r.lhs, lr.root)
			}
		}
		return nil
	})
}

// Compare the original rule positions as well as the action. A terminal and
// an operator may have the same shift target if they share a transition.
func validateIndependentMarkerShift(expr string, lr *lrModel, state int, item lrItem, member int) error {
	r := lr.rules[item.rule]
	pos := r.rhsPos[item.dot]
	token := lr.terms[member]
	target, ok := lr.transitions[state][r.rhs[item.dot]]
	if !ok || !lr.effective[state][member].equal(lrAction{kind: actShift, nextState: target}) {
		return newSourceError(pos, "Lemon does not always shift independent suffix marker %s in rule %s (root %s)", token, r.lhs, lr.root)
	}
	for _, other := range lr.states[state] {
		arm := lr.rules[other.rule]
		if arm.lhs != expr {
			continue
		}
		if other.dot < len(arm.rhs) && slices.Contains(lr.syms[arm.rhs[other.dot]].members, member) {
			return newSourceError(pos, "independent suffix marker %s in rule %s overlaps an expression shift at %s (root %s)", token, r.lhs, arm.rhsPos[other.dot].format(""), lr.root)
		}
	}
	return nil
}

type markerWitness struct {
	state     int
	shiftItem lrItem
}

// An outside use can take the marker after reductions, including an empty
// caller reduction that wins over a completed expression sharing its prefix.
// The union of possible reduction gotos identifies potential competitors.
// Reachability here only rejects unproved separation.
func validateMarkerReductions(expr string, lr *lrModel, member int, shifts []markerWitness) error {
	predecessors := make([][]int, len(lr.states))
	for state, actions := range lr.effective {
		act := actions[member]
		if act.kind == actReduce {
			for after := range lr.reductionGotos[state][act.ruleID] {
				predecessors[after] = append(predecessors[after], state)
			}
		}
	}
	seen := make([]bool, len(lr.states))
	queue := make([]markerWitness, 0, len(shifts))
	for _, shift := range shifts {
		if !seen[shift.state] {
			seen[shift.state] = true
			queue = append(queue, shift)
		}
	}
	for i := 0; i < len(queue); i++ {
		witness := queue[i]
		for _, item := range lr.states[witness.state] {
			r := lr.rules[item.rule]
			if r.lhs == expr && item.dot == len(r.rhs) && lr.reductionBlocked(witness.state, r, member) {
				caller := lr.rules[witness.shiftItem.rule]
				return newSourceError(caller.rhsPos[witness.shiftItem.dot], "independent suffix marker %s in rule %s blocks an expression reduction at %s (root %s)", lr.terms[member], caller.lhs, r.lhsPos.format(""), lr.root)
			}
		}
		for _, pred := range predecessors[witness.state] {
			if !seen[pred] {
				seen[pred] = true
				queue = append(queue, markerWitness{state: pred, shiftItem: witness.shiftItem})
			}
		}
	}
	return nil
}

func validateLRAliasEntry(expr string, alias *exprAlias, lr *lrModel, state, aliasID int) error {
	afterAlias := lr.transitions[state][aliasID]
	operandFirst := lr.firstNT[lr.ntIndex[expr]]
	for _, rid := range lr.ruleIndex[alias.name] {
		rule := lr.rules[rid]
		path := state
		for i, sid := range rule.rhs {
			next, ok := lr.transitions[path][sid]
			if !ok {
				return newSourceError(alias.pos, "missing Lemon operator transition for %s", alias.name)
			}
			members := lr.syms[sid].members
			shift := lrAction{kind: actShift, nextState: next}
			for t, act := range lr.effective[path][:lr.termEOF] {
				declared := slices.Contains(members, t)
				if declared == act.equal(shift) {
					continue
				}
				// At the start of an operator the expression can reduce
				// first, as directed by Lemon's precedence resolution.
				if i == 0 && declared && act.kind == actReduce {
					reduced := lr.rules[act.ruleID]
					shiftLevel := lr.termPrecLevel[t]
					if reduced.lhs == expr && shiftLevel != 0 && (reduced.precLevel > shiftLevel ||
						(reduced.precLevel == shiftLevel && lr.termPrecAssoc[t] == PrecLeft)) {
						continue
					}
				}
				return newSourceError(rule.rhsPos[i], "nonterminal infix operator %s has a conflicting shift or %%fallback on %s", alias.name, lr.terms[t])
			}
			path = next
		}
		reduce := lrAction{kind: actReduce, ruleID: rid}
		for t := range lr.terms {
			first := false
			for tok := t; tok >= 0; tok = lr.fallbackNext[tok] {
				if operandFirst[tok] {
					first = true
					break
				}
			}
			if first && (lr.effective[afterAlias][t].kind != actShift || !lr.effective[path][t].equal(reduce)) {
				return newSourceError(alias.pos, "nonterminal infix operator %s cannot distinguish its helper from the operand on %s", alias.name, lr.terms[t])
			}
		}
	}
	return nil
}

type sharedExprLead struct {
	ordinary map[int]bool
	helpers  map[string]bool
	pos      Pos
}

func newSharedExprLead(b *exprLeadBucket) sharedExprLead {
	lead := sharedExprLead{ordinary: map[int]bool{}, helpers: map[string]bool{}}
	for _, tail := range b.infixes {
		lead.ordinary[tail.altIndex] = true
		lead.pos = tail.pos
	}
	for _, tail := range b.postfixes {
		if tail.helper == "" {
			lead.ordinary[tail.origin.altIndex] = true
		} else {
			lead.helpers[tail.helper] = true
		}
		lead.pos = tail.pos
	}
	for _, tail := range b.aliases {
		lead.helpers[tail.helper] = true
		lead.pos = tail.pos
	}
	return lead
}

func (lead sharedExprLead) ownsPrefix(expr string, r lrRule, dot int, prefix []int) bool {
	if r.lhs == expr && lead.ordinary[r.altIdx] {
		return dot > 0 && slices.Equal(r.rhs[1:dot], prefix)
	}
	return lead.helpers[r.lhs] && slices.Equal(r.rhs[:dot], prefix)
}

// A shared lead may advance several operator items, but must keep the same
// owner through any precedence reductions and cannot also advance a caller.
// Once it shifts, each ordinary terminal continuation and reduction is checked
// at its original item position. The helper validators check helper reductions
// separately because their caller tails start after the helper goto.
func validateSharedExprLead(expr, token string, fallbackTokens []string, lead sharedExprLead, opTokens, helpers map[string]bool, lr *lrModel) error {
	term, ok := lr.termIndex[token]
	if !ok {
		return nil
	}
	leadTerms := []int{term}
	for _, fallback := range fallbackTokens {
		if t, present := lr.termIndex[fallback]; present {
			leadTerms = append(leadTerms, t)
		}
	}
	if err := walkExprCallerContinuations(expr, lr, func(r lrRule, _, dot int) error {
		for _, t := range leadTerms {
			if startsOn(lr, lr.syms[r.rhs[dot]], t) {
				return newSourceError(r.rhsPos[dot], "caller %s of expr %s overlaps shared operator lead %s at %s for root %s on %s", r.lhs, expr, token, lead.pos.format(""), lr.root, lr.termName(t))
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for state, items := range lr.states {
		atLead := false
		for _, item := range items {
			r := lr.rules[item.rule]
			if item.dot < len(r.rhs) && lead.ownsPrefix(expr, r, item.dot, nil) &&
				slices.Contains(lr.syms[r.rhs[item.dot]].members, term) {
				atLead = true
				break
			}
		}
		if atLead {
			for _, t := range leadTerms {
				action, hit := lr.actionAt(state, t)
				for _, other := range items {
					r := lr.rules[other.rule]
					if other.dot < len(r.rhs) && lr.actionShiftsSymbol(state, action, hit, r.rhs[other.dot]) &&
						!lead.ownsPrefix(expr, r, other.dot, nil) {
						return newSourceError(r.rhsPos[other.dot], "shared operator lead %s at %s also advances %s for root %s on %s", token, lead.pos.format(""), r.lhs, lr.root, lr.termName(t))
					}
				}
			}
		}
		for _, item := range items {
			r := lr.rules[item.rule]
			if r.lhs != expr || !lead.ordinary[r.altIdx] || item.dot < 2 {
				continue
			}
			if err := validateSharedOrdinaryTail(expr, token, lead, opTokens, helpers, lr, state, item); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateSharedOrdinaryTail(expr, leadToken string, lead sharedExprLead, opTokens, helpers map[string]bool, lr *lrModel, state int, item lrItem) error {
	r := lr.rules[item.rule]
	if item.dot == len(r.rhs) {
		endsInExpr := lr.syms[r.rhs[len(r.rhs)-1]].name == expr
		for term := 0; term <= lr.termEOF; term++ {
			if !lr.reductionBlocked(state, r, term) {
				continue
			}
			action, hit := lr.actionAt(state, term)
			if endsInExpr && hit >= 0 && opTokens[lr.termName(hit)] {
				level := lr.termPrecLevel[hit]
				if (action.kind == actShift && (level > r.precLevel ||
					(level == r.precLevel && lr.termPrecAssoc[hit] == PrecRight)) &&
					shiftContinuesExpr(expr, helpers, lr, state, action, hit)) ||
					(action.kind == actError && level == r.precLevel && lr.termPrecAssoc[hit] == PrecNonAssoc) {
					continue
				}
			}
			// A longer ordinary or helper arm with the same prefix
			// may shift where a shorter postfix could reduce. The
			// emitted shorter arm excludes those extension tokens.
			if !endsInExpr && slices.ContainsFunc(lr.states[state], func(next lrItem) bool {
				arm := lr.rules[next.rule]
				return next.dot < len(arm.rhs) && lead.ownsPrefix(expr, arm, next.dot, r.rhs[1:]) &&
					lr.actionShiftsSymbol(state, action, hit, arm.rhs[next.dot])
			}) {
				continue
			}
			return newSourceError(r.lhsPos, "shared operator %s in expr %s cannot preserve the original reduction on %s for root %s (%s)", leadToken, expr, lr.termName(term), lr.root, lr.describeAction(state, action, hit))
		}
		return nil
	}
	sid := r.rhs[item.dot]
	sym := lr.syms[sid]
	if sym.kind == lrSymNT {
		if sym.name == expr {
			for term, first := range lr.firstNT[sym.ntID] {
				action, hit := lr.actionAt(state, term)
				if first && action.kind != actShift {
					return newSourceError(r.rhsPos[item.dot], "shared operator %s in expr %s blocks its operand on %s for root %s (%s)", leadToken, expr, lr.termName(term), lr.root, lr.describeAction(state, action, hit))
				}
			}
		}
		// Non-expression children are checked at their original positions
		// by the expression tail lowering pass.
		return nil
	}
	for _, term := range sym.members {
		action, hit := lr.actionAt(state, term)
		if !lr.actionShiftsSymbol(state, action, hit, sid) || hit != term {
			return newSourceError(r.rhsPos[item.dot], "shared operator %s in expr %s cannot shift continuation %s for root %s (%s)", leadToken, expr, lr.termName(term), lr.root, lr.describeAction(state, action, hit))
		}
		for _, next := range lr.states[state] {
			arm := lr.rules[next.rule]
			if next.dot < len(arm.rhs) && lr.actionShiftsSymbol(state, action, hit, arm.rhs[next.dot]) &&
				!lead.ownsPrefix(expr, arm, next.dot, r.rhs[1:item.dot]) {
				return newSourceError(r.rhsPos[item.dot], "shared operator continuation %s overlaps %s at %s for root %s", lr.termName(term), arm.lhs, arm.rhsPos[next.dot].format(""), lr.root)
			}
		}
	}
	return nil
}

// A nonassociative guard represents an original explicit error. A pending
// shift-reduce action can finish the rule before Lemon checks the same-tier
// token. Preserve that reduction rather than adding an error at this point.
func sharedNonassocEndGuard(expr string, altIndex int, pos Pos, peers, roots []string, models map[string]*lrModel) ([]string, error) {
	if len(peers) == 0 {
		return nil, nil
	}
	type witness struct {
		blocked bool
		root    string
		state   int
	}
	actions := map[string]witness{}
	for _, root := range roots {
		lr := models[root]
		if lr == nil {
			continue
		}
		for state, items := range lr.states {
			for _, item := range items {
				r := lr.rules[item.rule]
				if r.lhs != expr || r.altIdx != altIndex || item.dot != len(r.rhs) {
					continue
				}
				for _, peer := range peers {
					term, present := lr.termIndex[peer]
					if !present {
						continue
					}
					action, hit := lr.actionAt(state, term)
					reduces := action.equal(lrAction{kind: actReduce, ruleID: r.id})
					blocked := action.kind == actError && hit == term &&
						lr.termPrecAssoc[term] == PrecNonAssoc && lr.termPrecLevel[term] == r.precLevel
					if !reduces && !blocked {
						return nil, newSourceError(pos, "cannot preserve %%nonassoc expression end on %s for root %s (%s)", peer, root, lr.describeAction(state, action, hit))
					}
					if earlier, found := actions[peer]; found && earlier.blocked != blocked {
						return nil, newSourceError(pos, "%%nonassoc rule has incompatible end actions on %s at root %s state %d and root %s state %d", peer, earlier.root, earlier.state, root, state)
					}
					actions[peer] = witness{blocked: blocked, root: root, state: state}
				}
			}
		}
	}
	var guard []string
	for _, peer := range peers {
		if actions[peer].blocked {
			guard = append(guard, peer)
		}
	}
	return guard, nil
}

// A precedence shift must continue the expression. A shared table target
// alone would allow an enclosing caller to take the same operator token.
func shiftContinuesExpr(expr string, helpers map[string]bool, lr *lrModel, state int, action lrAction, hit int) bool {
	shifted := false
	for _, item := range lr.states[state] {
		r := lr.rules[item.rule]
		if item.dot == len(r.rhs) || !lr.actionShiftsSymbol(state, action, hit, r.rhs[item.dot]) {
			continue
		}
		ordinary := r.lhs == expr && item.dot == 1 && lr.syms[r.rhs[0]].name == expr
		helper := item.dot == 0 && helpers[r.lhs]
		if !ordinary && !helper {
			return false
		}
		shifted = true
	}
	return shifted
}
