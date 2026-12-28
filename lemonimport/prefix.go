package lemonimport

import (
	"fmt"
	"slices"
)

// nullableListPrefix retains the original rule identities. A synthetic
// direct-list rule has no corresponding item in the original LR models.
type nullableListPrefix struct {
	name      string
	emptyAlt  int
	loopAlt   int
	parentRef RHSSymbol
	separator RHSSymbol
}

func proveNullablePrefixLists(g *Grammar, reach []*Production, roots []string, lrByRoot map[string]*lrModel) (map[string]listSpec, error) {
	lists := make(map[string]listSpec)
	var sharedChoices []prefixItemChoice
	hasRecursiveItems := false
	for _, parent := range reach {
		prefix := findNullableListPrefix(g, parent)
		if prefix == nil {
			continue
		}
		for _, root := range roots {
			if root == prefix.name {
				return nil, newSourceError(prefix.parentRef.Pos, "nullable prefix %s for list %s cannot also be a selected root", prefix.name, parent.Name)
			}
		}
		for _, caller := range reach {
			for _, alt := range caller.Alternatives {
				for i, sym := range alt.Symbols {
					if isSingleExprSelf(sym, prefix.name) && (caller != parent || i != 0) {
						return nil, newSourceError(sym.Pos, "nullable prefix %s for list %s also used in %s", prefix.name, parent.Name, caller.Name)
					}
				}
			}
		}
		for _, root := range roots {
			lr := lrByRoot[root]
			if len(lr.ruleIndex[parent.Name]) == 0 {
				continue
			}
			if err := prefix.proveInRoot(lr, parent.Name, &sharedChoices); err != nil {
				return nil, err
			}
			hasRecursiveItems = hasRecursiveItems || lr.hasRecursivePrefixItems
		}
		lists[parent.Name] = listSpec{nullablePrefix: prefix}
	}
	for _, root := range roots {
		lr := lrByRoot[root]
		lr.hasRecursivePrefixItems = hasRecursiveItems
		for _, choice := range sharedChoices {
			if err := choice.prove(lr); err != nil {
				return nil, err
			}
		}
	}
	return lists, nil
}

func findNullableListPrefix(g *Grammar, parent *Production) *nullableListPrefix {
	if len(parent.Alternatives) == 0 {
		return nil
	}
	first := parent.Alternatives[0].Symbols
	if len(first) == 0 || len(first[0].Members) != 0 {
		return nil
	}
	name := first[0].Name
	p := g.ByName[name]
	if p == nil || p == parent || len(p.Alternatives) != 2 {
		return nil
	}
	for _, alt := range parent.Alternatives {
		if len(alt.Symbols) == 0 || !isSingleExprSelf(alt.Symbols[0], name) {
			return nil
		}
	}
	for i, alt := range p.Alternatives {
		if len(alt.Symbols) != 0 {
			continue
		}
		loop := p.Alternatives[1-i].Symbols
		if len(loop) != 2 || !isSingleExprSelf(loop[0], parent.Name) {
			return nil
		}
		sep := loop[1]
		if len(sep.Members) != 0 || g.ByName[sep.Name] != nil || g.ClassByName[sep.Name] != nil {
			return nil
		}
		return &nullableListPrefix{name: name, emptyAlt: i, loopAlt: 1 - i, parentRef: loop[0], separator: sep}
	}
	return nil
}

func (p nullableListPrefix) proveInRoot(lr *lrModel, parent string, sharedChoices *[]prefixItemChoice) error {
	empty := lr.ruleIndex[p.name][p.emptyAlt]
	loop := lr.ruleIndex[p.name][p.loopAlt]
	sep := lr.termIndex[p.separator.Name]
	initial := lr.firstNT[lr.ntIndex[parent]]
	itemRules, recursiveRules, err := p.checkItemShape(lr, parent, sep, sharedChoices)
	if err != nil {
		return err
	}

	if len(recursiveRules) > 0 {
		lr.hasRecursivePrefixItems = true
		for st, items := range lr.states {
			for _, it := range items {
				if it.dot == 1 && recursiveRules[it.rule] {
					if err := checkPrefixRecursiveCall(lr, st, lr.rules[it.rule]); err != nil {
						return err
					}
				}
			}
		}
	}
	for st, items := range lr.states {
		for _, it := range items {
			r := lr.rules[it.rule]
			switch {
			case r.id == empty:
				// The item still owns its first lookahead after the empty
				// reduction. The prefix goto advances only parent arms.
				for t, starts := range initial {
					if starts && lr.effective[st][t] != (lrAction{kind: actReduce, ruleID: empty}) {
						return prefixActionError(lr, st, t, r.lhsPos, "empty-prefix entry for "+parent, "reduce "+p.name)
					}
				}
			case r.id == loop && it.dot == 1:
				if err := checkPrefixShift(lr, st, r, it.dot, "separator for "+parent); err != nil {
					return err
				}
			case r.id == loop && it.dot == len(r.rhs):
				// The exact two-symbol reduction returns to the same
				// entry stack state and pushes the same prefix goto.
				for t, starts := range initial {
					if starts && lr.effective[st][t] != (lrAction{kind: actReduce, ruleID: loop}) {
						return prefixActionError(lr, st, t, r.lhsPos, "continuation after "+p.separator.Name, "reduce "+p.name)
					}
				}
			case (r.lhs == parent && it.dot > 0) || itemRules[r.lhs]:
				if len(recursiveRules) > 0 && r.lhs == parent && it.dot == 1 {
					if err := checkRecursivePrefixItemEntry(lr, st, r); err != nil {
						return err
					}
				}
				if it.dot == len(r.rhs) {
					for t := 0; t <= lr.termEOF; t++ {
						if lr.reductionBlocked(st, r, t) {
							return prefixActionError(lr, st, t, r.lhsPos, "item of "+parent, "reduce "+r.lhs)
						}
					}
				} else if lr.syms[r.rhs[it.dot]].kind != lrSymNT {
					if err := checkPrefixShift(lr, st, r, it.dot, "item of "+parent); err != nil {
						return err
					}
				}
			}

			if r.id != loop && it.dot < len(r.rhs) && lr.syms[r.rhs[it.dot]].name == parent {
				if err := checkPrefixCaller(lr, st, r, it.dot, sep, parent); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkItemShape checks consuming items and records shared-shift choices for
// per-root action proofs. A helper may call itself between two distinct
// terminal delimiters. All other helper edges must remain acyclic.
func (p nullableListPrefix) checkItemShape(lr *lrModel, parent string, sep int, sharedChoices *[]prefixItemChoice) (map[string]bool, map[int]bool, error) {
	checked := make(map[string]bool)
	recursive := make(map[int]bool)
	visiting := map[string]bool{parent: true, p.name: true}
	var checkArms func(string, int) error
	checkArms = func(name string, skip int) error {
		ids := lr.ruleIndex[name]
		hasBase := false
		for altIdx, rid := range ids {
			r := lr.rules[rid]
			nullable := true
			for i := skip; i < len(r.rhs); i++ {
				sym := lr.syms[r.rhs[i]]
				if sym.kind != lrSymNT {
					nullable = false
					continue
				}
				nullable = nullable && lr.nullable[sym.ntID]
				pos := r.rhsPos[i]
				if visiting[sym.name] {
					if name != parent && sym.name == name && i == 1 && len(r.rhs) == 3 &&
						lr.syms[r.rhs[0]].kind == lrSymTok && lr.syms[r.rhs[2]].kind == lrSymTok && r.rhs[0] != r.rhs[2] {
						if lr.nullable[sym.ntID] {
							return newSourceError(pos, "nullable recursive item helper %s in list %s under root %s", name, parent, lr.root)
						}
						recursive[r.id] = true
						continue
					}
					return newSourceError(pos, "cyclic item %s in list %s under root %s", sym.name, parent, lr.root)
				}
				if !checked[sym.name] {
					visiting[sym.name] = true
					if err := checkArms(sym.name, 0); err != nil {
						return err
					}
					delete(visiting, sym.name)
					checked[sym.name] = true
				}
			}
			hasBase = hasBase || !recursive[r.id]
			if name == parent {
				if nullable {
					return newSourceError(r.lhsPos, "nullable item in list %s under root %s", parent, lr.root)
				}
				if prefixSequenceStartsOn(lr, r.rhs[skip:], sep) {
					return newSourceError(r.rhsPos[skip], "separator %s can start an item of list %s under root %s", p.separator.Name, parent, lr.root)
				}
			}
			for _, prevID := range ids[:altIdx] {
				if err := checkPrefixItemChoice(lr, r, lr.rules[prevID], skip, sharedChoices); err != nil {
					return err
				}
			}
		}
		if !hasBase {
			r := lr.rules[ids[0]]
			return newSourceError(r.lhsPos, "recursive item helper %s has no base in list %s under root %s", name, parent, lr.root)
		}
		return nil
	}
	if err := checkArms(parent, 1); err != nil {
		return nil, nil, err
	}
	return checked, recursive, nil
}

func checkRecursivePrefixItemEntry(lr *lrModel, st int, arm lrRule) error {
	for t := range lr.terms {
		if !prefixSequenceStartsOn(lr, arm.rhs[1:], t) {
			continue
		}
		proof := newListEntryProof(lr, t)
		entry := proof.traceListEntryRule(st, arm, 1)
		if entry.action != actShift {
			return prefixActionError(lr, entry.witness.state, t, arm.rhsPos[1], "item entry for "+arm.lhs, "shift through item")
		}
	}
	return nil
}

// The terminal opener has already shifted. Prove the next first shift and
// summarize each nested arm's return using its original completion and goto
// on the closer. A further call is checked at its own LR item, without
// enumerating recursion depths or treating another predecessor as this caller.
func checkPrefixRecursiveCall(lr *lrModel, st int, r lrRule) error {
	const dot = 1
	sid := r.rhs[dot]
	pos := r.rhsPos[dot]
	after, ok := lr.transitions[st][sid]
	if !ok || !slices.Contains(lr.states[after], lrItem{rule: r.id, dot: dot + 1}) {
		return newSourceError(pos, "missing recursive return goto for %s under root %s", r.lhs, lr.root)
	}
	role := "recursive call to " + r.lhs
	for t, starts := range lr.firstNT[r.lhsNT] {
		if starts && !lr.shiftsThroughListChild(st, r.lhs, t) {
			return prefixActionError(lr, st, t, pos, role, "shift through child")
		}
	}

	closer := lr.syms[r.rhs[dot+1]].members[0]
	for _, childID := range lr.ruleIndex[r.lhs] {
		child := lr.rules[childID]
		end, ok := lr.gotoPath(st, child.rhs)
		if !ok || !lr.reductionGotos[end][childID][after] {
			return newSourceError(pos, "missing reduction path to recursive return goto for %s under root %s", r.lhs, lr.root)
		}
		if lr.effective[end][closer] != (lrAction{kind: actReduce, ruleID: childID}) {
			return prefixActionError(lr, end, closer, pos, "recursive return to "+r.lhs, "reduce "+child.lhs)
		}
	}
	return nil
}

func checkPrefixItemChoice(lr *lrModel, a, b lrRule, skip int, sharedChoices *[]prefixItemChoice) error {
	dot := skip
	for dot < len(a.rhs) && dot < len(b.rhs) && a.rhs[dot] == b.rhs[dot] {
		dot++
	}
	if dot == len(a.rhs) || dot == len(b.rhs) {
		// A shorter arm is safe only if the original LR reduction
		// wins on every required lookahead, checked in proveInRoot.
		return nil
	}
	for t := range lr.terms {
		if !prefixSequenceStartsOn(lr, a.rhs[dot:], t) || !prefixSequenceStartsOn(lr, b.rhs[dot:], t) {
			continue
		}
		short, long := a, b
		if len(a.rhs) > len(b.rhs) {
			short, long = b, a
		}
		if dot == skip && len(short.rhs) == dot+1 && len(long.rhs) >= dot+3 &&
			lr.syms[short.rhs[dot]].kind == lrSymNT && lr.syms[long.rhs[dot]].kind == lrSymNT &&
			lr.syms[long.rhs[dot+1]].kind == lrSymTok {
			choice := prefixItemChoice{name: a.lhs, shortAlt: short.altIdx, longAlt: long.altIdx, dot: dot}
			if !slices.Contains(*sharedChoices, choice) {
				*sharedChoices = append(*sharedChoices, choice)
			}
			return nil
		}
		return newSourceError(a.rhsPos[dot], "overlapping item alternatives in %s on %s under root %s, also at %s", a.lhs, lr.termName(t), lr.root, b.rhsPos[dot].format(""))
	}
	return nil
}

// prefixItemChoice identifies the same pair in every selected root, including
// roots that call the shared helper without reaching the list.
type prefixItemChoice struct {
	name              string
	shortAlt, longAlt int
	dot               int
}

func (choice prefixItemChoice) prove(lr *lrModel) error {
	ids := lr.ruleIndex[choice.name]
	if len(ids) == 0 {
		return nil
	}
	short, long := lr.rules[ids[choice.shortAlt]], lr.rules[ids[choice.longAlt]]
	dot := choice.dot
	shortLead, longLead := lr.syms[short.rhs[dot]], lr.syms[long.rhs[dot]]
	marker := lr.syms[long.rhs[dot+1]]
	term := marker.members[0]
	for source, target := range lr.fallbackNext {
		if target >= 0 && (source == term || target == term) {
			return newSourceError(long.rhsPos[dot+1], "shared item alternative in %s uses fallback on discriminator %s under root %s", choice.name, marker.name, lr.root)
		}
	}
	for i, sid := range long.rhs[dot+2:] {
		sym := lr.syms[sid]
		if sym.kind == lrSymNT && lr.nullable[sym.ntID] {
			return newSourceError(long.rhsPos[dot+2+i], "shared item alternative in %s has a nullable operand after %s under root %s", choice.name, marker.name, lr.root)
		}
	}

	// Match the exact symbol, beyond a token appearing in both FIRST sets.
	shortRules, okShort := prefixLeadRules(lr, shortLead)
	longRules, okLong := prefixLeadRules(lr, longLead)
	if !okShort || !okLong {
		return newSourceError(long.rhsPos[dot], "overlapping item alternatives in %s under root %s require single-shift leads at %s and %s", choice.name, lr.root, short.rhsPos[dot].format(""), long.rhsPos[dot].format(""))
	}

	pair := prefixItemPair{
		short: short, long: long, shortRules: shortRules, longRules: longRules, dot: dot, marker: term,
	}
	for entry, items := range lr.states {
		if slices.Contains(items, lrItem{rule: short.id, dot: dot}) {
			if err := pair.proveAt(lr, entry); err != nil {
				return err
			}
		}
	}
	if lr.prefixItemEndGuards == nil {
		lr.prefixItemEndGuards = make(map[int][]string)
	}
	lr.prefixItemEndGuards[short.id] = append(lr.prefixItemEndGuards[short.id], marker.name)
	return nil
}

func prefixLeadRules(lr *lrModel, lead lrSym) (map[int]int, bool) {
	out := make(map[int]int)
	for _, id := range lr.ruleIndex[lead.name] {
		r := lr.rules[id]
		if len(r.rhs) != 1 || lr.syms[r.rhs[0]].kind == lrSymNT {
			return nil, false
		}
		for _, t := range lr.syms[r.rhs[0]].members {
			if _, exists := out[t]; exists {
				return nil, false
			}
			out[t] = id
		}
	}
	return out, len(out) != 0
}

type prefixItemPair struct {
	short, long           lrRule
	shortRules, longRules map[int]int
	dot, marker           int
}

func (pair prefixItemPair) proveAt(lr *lrModel, entry int) error {
	short, long, dot := pair.short, pair.long, pair.dot
	role := "shared item alternative in " + short.lhs
	shortEnd, hasShort := lr.transitions[entry][short.rhs[dot]]
	longNext, hasLong := lr.transitions[entry][long.rhs[dot]]
	if !hasShort || !hasLong || !slices.Contains(lr.states[longNext], lrItem{rule: long.id, dot: dot + 1}) {
		return newSourceError(long.rhsPos[dot], "missing shared item goto for %s under root %s", short.lhs, lr.root)
	}
	if lr.reductionExpected(shortEnd, short.id, pair.marker) {
		return newSourceError(long.rhsPos[dot+1], "caller of %s competes for discriminator %s under root %s (state %d), short alternative at %s", short.lhs, lr.termName(pair.marker), lr.root, shortEnd, short.lhsPos.format(""))
	}
	if err := checkPrefixShift(lr, longNext, long, dot+1, role); err != nil {
		return err
	}
	operand := lr.transitions[longNext][long.rhs[dot+1]]
	for t := range lr.terms {
		if prefixSequenceStartsOn(lr, long.rhs[dot+2:], t) {
			proof := newListEntryProof(lr, t)
			result := proof.traceListEntryRule(operand, long, dot+2)
			if result.action != actShift {
				return prefixActionError(lr, result.witness.state, t, long.rhsPos[dot+2], role, "shift through the required operand")
			}
		}
	}
	returns, err := pair.shortReturnLookaheads(lr, entry, shortEnd)
	if err != nil {
		return err
	}
	checkedShifts := make(map[int]bool)
	for t := range lr.terms {
		aid, sharesShort := pair.shortRules[t]
		bid, sharesLong := pair.longRules[t]
		if !sharesShort || !sharesLong {
			continue
		}
		a, b := lr.rules[aid], lr.rules[bid]
		if a.rhs[0] != b.rhs[0] || !lr.shiftedSymbol(entry, t, a.rhs[0]) {
			return prefixActionError(lr, entry, t, long.rhsPos[dot], role, "one shared shift")
		}
		if !checkedShifts[a.rhs[0]] {
			if err := checkPrefixShift(lr, entry, a, 0, role); err != nil {
				return err
			}
			checkedShifts[a.rhs[0]] = true
		}
		shifted := lr.transitions[entry][a.rhs[0]]
		if !lr.reductionGotos[shifted][bid][longNext] || lr.effective[shifted][pair.marker] != (lrAction{kind: actReduce, ruleID: bid}) {
			return prefixActionError(lr, shifted, pair.marker, long.rhsPos[dot], role, "reduce "+b.lhs+" into the required continuation")
		}
		if !lr.reductionGotos[shifted][aid][shortEnd] {
			return newSourceError(short.rhsPos[dot], "missing return goto for %s under root %s", a.lhs, lr.root)
		}
		for _, look := range returns {
			if lr.effective[shifted][look] != (lrAction{kind: actReduce, ruleID: aid}) {
				return prefixActionError(lr, shifted, look, a.lhsPos, role, "reduce "+a.lhs+" into the short alternative")
			}
		}
	}
	return nil
}

func (pair prefixItemPair) shortReturnLookaheads(lr *lrModel, entry, end int) ([]int, error) {
	short := pair.short
	role := "shared item alternative in " + short.lhs
	var returns []int
	for look := 0; look <= lr.termEOF; look++ {
		// A compressed default reduction does not establish a return.
		// The completed arm needs a lookahead from its owning continuation.
		if !lr.reductionExpected(end, short.id, look) {
			continue
		}
		proof := newListEntryProof(lr, look)
		required, matched := prefixItemReturns(proof, entry, short, pair.dot)
		if !required {
			// The LALR reduction state can merge lookaheads from
			// different entries, for example a list item and a nested
			// call that can only end at its own closer.
			continue
		}
		if lr.effective[end][look] != (lrAction{kind: actReduce, ruleID: short.id}) {
			return nil, prefixActionError(lr, end, look, short.lhsPos, role, "reduce "+short.lhs+" into its caller")
		}
		if !matched {
			return nil, prefixActionError(lr, end, look, short.lhsPos, role, "follow the original caller continuation")
		}
		returns = append(returns, look)
	}
	if len(returns) == 0 {
		return nil, newSourceError(short.lhsPos, "no caller continuation for shared item alternative in %s under root %s (state %d)", short.lhs, lr.root, end)
	}
	return returns, nil
}

// Walk from the known position in a reducing rule to its original caller
// items. A lookahead can belong to a nullable continuation only if this call
// can take the caller's reduction and goto on that same lookahead.
func prefixItemReturns(proof *listEntryProof, entry int, short lrRule, dot int) (required, matched bool) {
	type returnPath struct {
		listEntryKey
		blocked bool
	}
	lr := proof.lr
	initial := returnPath{listEntryKey: listEntryKey{state: entry, item: lrItem{rule: short.id, dot: dot}}}
	queue := []returnPath{initial}
	seen := map[returnPath]bool{initial: true}
	for pos := 0; pos < len(queue); pos++ {
		path := queue[pos]
		rule := lr.rules[path.item.rule]
		lhs := lr.symIndex["nt:"+rule.lhs]
		end, ok := lr.gotoPath(path.state, rule.rhs[path.item.dot:])
		if !ok {
			continue
		}

		// Find each predecessor in which this exact rule position can
		// start, then advance its original caller item on the goto.
		starts := lr.states
		base := 0
		if path.item.dot == 0 {
			base = path.state
			starts = starts[base : base+1]
		}
		for i, items := range starts {
			start := base + i
			if !slices.Contains(items, lrItem{rule: rule.id}) {
				continue
			}
			if at, ok := lr.gotoPath(start, rule.rhs[:path.item.dot]); !ok || at != path.state {
				continue
			}
			after, ok := lr.transitions[start][lhs]
			if !ok || !lr.reductionGotos[end][rule.id][after] {
				continue
			}
			for _, it := range items {
				caller := lr.rules[it.rule]
				if it.dot == len(caller.rhs) || caller.rhs[it.dot] != lhs {
					continue
				}
				if caller.id == 0 {
					if proof.term == lr.termEOF {
						required = true
						if path.blocked || lr.effective[after][proof.term].kind != actAccept {
							return true, false
						}
					}
					continue
				}

				suffix := caller.rhs[it.dot+1:]
				action := proof.traceListEntryRule(after, caller, it.dot+1).action
				for t := proof.term; t >= 0; t = lr.fallbackNext[t] {
					if prefixSequenceStartsOn(lr, suffix, t) {
						required = true
						if path.blocked || action != actShift {
							return true, false
						}
						break
					}
				}
				if prefixNullable(lr, suffix) {
					next := returnPath{
						listEntryKey: listEntryKey{state: after, item: lrItem{rule: caller.id, dot: it.dot + 1}},
						blocked:      path.blocked || action != actReduce,
					}
					if !seen[next] {
						seen[next] = true
						queue = append(queue, next)
					}
				}
			}
		}
	}
	return required, true
}

func prefixNullable(lr *lrModel, rhs []int) bool {
	for _, sid := range rhs {
		sym := lr.syms[sid]
		if sym.kind != lrSymNT || !lr.nullable[sym.ntID] {
			return false
		}
	}
	return true
}

func prefixSequenceStartsOn(lr *lrModel, rhs []int, t int) bool {
	for _, sid := range rhs {
		sym := lr.syms[sid]
		if prefixSymbolStartsOn(lr, sym, t) {
			return true
		}
		if sym.kind != lrSymNT || !lr.nullable[sym.ntID] {
			break
		}
	}
	return false
}

func prefixSymbolStartsOn(lr *lrModel, sym lrSym, t int) bool {
	if sym.kind == lrSymNT {
		return t < lr.termEOF && lr.firstNT[sym.ntID][t]
	}
	return slices.Contains(sym.members, t)
}

func checkPrefixShift(lr *lrModel, st int, r lrRule, dot int, role string) error {
	sid := r.rhs[dot]
	sym := lr.syms[sid]
	for t := 0; t <= lr.termEOF; t++ {
		shifts := lr.shiftedSymbol(st, t, sid)
		declared := slices.Contains(sym.members, t)
		if declared && !shifts {
			return prefixActionError(lr, st, t, r.rhsPos[dot], role, "shift "+sym.name)
		}
		if !declared && shifts {
			return prefixActionError(lr, st, t, r.rhsPos[dot], role, "shift only declared members of "+sym.name)
		}
	}
	return nil
}

// With a competing caller, repetition could stop before an incomplete tail
// and let the caller consume the separator. Inspect suffix FIRST and, through
// nullable suffixes, the caller's original completed-item lookahead. Include
// fallback targets because a caller matcher can accept those separator aliases.
func checkPrefixCaller(lr *lrModel, st int, r lrRule, dot, sep int, parent string) error {
	for t := sep; t >= 0; t = lr.fallbackNext[t] {
		suffixNullable := true
		for i := dot + 1; i < len(r.rhs); i++ {
			sym := lr.syms[r.rhs[i]]
			if prefixSymbolStartsOn(lr, sym, t) {
				return newSourceError(r.rhsPos[dot], "caller %s of list %s under root %s competes for separator %s at %s", r.lhs, parent, lr.root, lr.termName(sep), r.rhsPos[i].format(""))
			}
			if sym.kind != lrSymNT || !lr.nullable[sym.ntID] {
				suffixNullable = false
				break
			}
		}
		if suffixNullable {
			end, ok := lr.gotoPath(st, r.rhs[dot:])
			if ok && lr.la[end][r.id] != nil && lr.la[end][r.id][t] {
				after := lr.transitions[st][r.rhs[dot]]
				act, hit := lr.actionAt(after, sep)
				return newSourceError(r.rhsPos[dot], "caller %s of list %s under root %s competes for separator %s through the lookahead of %s at %s, Lemon selects %s", r.lhs, parent, lr.root, lr.termName(sep), r.lhs, r.lhsPos.format(""), lr.describeAction(after, act, hit))
			}
		}
	}
	return nil
}

func prefixActionError(lr *lrModel, st, t int, pos Pos, role, expected string) error {
	act, hit := lr.actionAt(st, t)
	winner := lr.describeAction(st, act, hit)
	if act.kind == actShift {
		for _, it := range lr.states[st] {
			r := lr.rules[it.rule]
			if it.dot < len(r.rhs) && lr.actionShiftsSymbol(st, act, hit, r.rhs[it.dot]) {
				winner += fmt.Sprintf(" at %s", r.rhsPos[it.dot].format(""))
				break
			}
		}
	}
	return newSourceError(pos, "nullable prefix %s under root %s on %s (state %d): expected %s, Lemon selects %s", role, lr.root, lr.termName(t), st, expected, winner)
}

// entersNullablePrefixList recognizes the exact proved empty-prefix reduction
// through LR closure on the first symbol of each caller rule. Skipping nullable
// siblings would require more reductions on this same lookahead.
func (l *lalrLowerer) entersNullablePrefixList(child string, term int, action lrAction) bool {
	r := l.lr.rules[action.ruleID]
	prefixRules := l.lr.ruleIndex[r.lhs]
	if len(r.rhs) != 0 || len(prefixRules) != 2 {
		return false
	}
	loop := l.lr.rules[prefixRules[1-r.altIdx]]
	if len(loop.rhs) != 2 {
		return false
	}
	parent := l.lr.syms[loop.rhs[0]]
	spec := l.listRules[parent.name]
	if parent.kind != lrSymNT || spec.nullablePrefix == nil || spec.nullablePrefix.name != r.lhs ||
		!l.lr.firstNT[parent.ntID][term] {
		return false
	}

	seen := map[string]bool{child: true}
	queue := []string{child}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		if name == parent.name {
			return true
		}
		for _, rid := range l.lr.ruleIndex[name] {
			rule := l.lr.rules[rid]
			if len(rule.rhs) == 0 {
				continue
			}
			first := l.lr.syms[rule.rhs[0]]
			if first.kind == lrSymNT && !seen[first.name] {
				seen[first.name] = true
				queue = append(queue, first.name)
			}
		}
	}
	return false
}

func (l *lalrLowerer) mayStartWithNullablePrefixList(child string, term int) bool {
	for name, spec := range l.listRules {
		if spec.nullablePrefix == nil {
			continue
		}
		nt, ok := l.lr.ntIndex[name]
		if ok && l.lr.firstNT[nt][term] && l.ntCanStartRule(child, name) {
			return true
		}
	}
	return false
}

func (l *lalrLowerer) materializeNullablePrefixList(name string, spec *listSpec) error {
	prefix := spec.nullablePrefix
	parent := l.g.ByName[name]
	alts := make([]Alternative, 0, 2*len(parent.Alternatives))
	for altIdx, alt := range parent.Alternatives {
		item := slices.Clone(alt.Symbols[1:])
		if err := l.resolveChildSeqInParentRules(name, "", item, func(_ *lrModel, r lrRule, _ []RHSSymbol) (int, bool) {
			return 1, r.altIdx == altIdx
		}, "nullable prefix item in "+name); err != nil {
			return err
		}
		for _, root := range l.roots {
			lr := l.lrByRoot[root]
			if ids := lr.ruleIndex[name]; len(ids) > 0 {
				if guards := lr.prefixItemEndGuards[ids[altIdx]]; len(guards) > 0 {
					item = append(item, RHSSymbol{GuardNot: guards})
				}
				break
			}
		}
		tail := append([]RHSSymbol{prefix.separator}, item...)
		spec.baseAlts = append(spec.baseAlts, item)
		spec.tails = append(spec.tails, tail)
		baseAlt, tailAlt := alt, alt
		baseAlt.Symbols = item
		tailAlt.Symbols = append([]RHSSymbol{prefix.parentRef}, tail...)
		alts = append(alts, baseAlt, tailAlt)
	}
	parent.Alternatives = alts
	return nil
}
