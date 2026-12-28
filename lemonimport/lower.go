package lemonimport

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
)

// lowerNonExprFromLALR rewrites non-expr, non-list productions across all
// reachable closure rules using exact LALR(1) state/lookahead/fallback tables:
//   - Expands %token_class and inline A|B multiterminals to effective accepted
//     terminal sets `(T | FB1 | ...)` per automaton step (preserving explicit
//     table overrides and %fallback chains).
//   - Preserves Lemon S/R and R/R winners by emitting `!tok` lookahead guards
//     at conflicting step entries (`blockedFirst`) and blocked reductions
//     (`blockedReduce`).
//   - Context-specializes non-recursive nonterminals when multiple LR call
//     sites have different effective behaviors.
//   - Fails closed with a SourceError (`file:line:col`) on `$eof` guards,
//     non-uniform conflicts inside recursive productions, or ambiguous fallback
//     redirections that Prosa/PEG cannot faithfully preserve.
func lowerNonExprFromLALR(
	g *Grammar,
	roots []string,
	exprSpecs map[string]ExprSpec,
	listRules map[string]listSpec,
	lrByRoot map[string]*lrModel,
) (*Grammar, error) {
	work := cloneGrammar(g)
	origWork := cloneGrammar(g)
	closureRoots := append([]string(nil), roots...)
	for _, spec := range exprSpecs {
		for _, op := range spec.Ops {
			if len(op.postfixHelperTails) == 0 {
				continue
			}
			for _, tail := range op.TailAlts {
				for _, sym := range tail {
					if _, terminal := symTerminalNames(g, sym); !terminal && g.ByName[sym.Name] != nil {
						closureRoots = append(closureRoots, sym.Name)
					}
				}
			}
		}
	}
	reach, inClosure := computeClosureOrdered(work, closureRoots)

	// Identify nonterminals outside exprSpecs/listRules and compute cyclic SCCs.
	isCyclic := computeNonExprCycles(work, reach, inClosure, exprSpecs, listRules)

	// Repetition cannot encode blocked list entry tokens or reductions.
	// Nullable-prefix lists have a separate proof over their original items.
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil {
			continue
		}
		for st, items := range lr.states {
			for _, it := range items {
				r := lr.rules[it.rule]
				if it.dot >= len(r.rhs) {
					if spec, isList := listRules[r.lhs]; isList && spec.nullablePrefix == nil {
						for t := 0; t <= lr.termEOF; t++ {
							if lr.reductionBlocked(st, r, t) {
								return nil, newSourceError(r.lhsPos, "cannot preserve blocked reduction of list %s on token %s", r.lhs, lr.termName(t))
							}
						}
					}
					continue
				}
				sym := lr.syms[r.rhs[it.dot]]
				if sym.kind != lrSymNT {
					continue
				}
				spec, isList := listRules[sym.name]
				if !isList || spec.nullablePrefix != nil {
					continue
				}
				for t := range lr.terms {
					if !lr.firstNT[sym.ntID][t] {
						continue
					}
					action, hit := lr.actionAt(st, t)
					witness := st
					if action.kind == actReduce {
						proof := newListEntryProof(lr, t)
						entered, last := proof.reducesIntoListEntry(st, sym)
						if entered {
							if spec.closer == "" {
								spec.reducingEntry = true
								listRules[sym.name] = spec
							}
							continue
						}
						witness = last
						action, hit = lr.actionAt(witness, t)
					} else if action.kind != actError {
						continue
					}
					pos := r.rhsPos[it.dot]
					if r.id == 0 {
						pos = lr.rules[lr.ruleIndex[sym.name][0]].lhsPos
					}
					return nil, newSourceError(pos,
						"caller %s conflicts with entering list rule %s on token %s from root %s: %s wins",
						r.lhs, sym.name, lr.termName(t), root, lr.describeAction(witness, action, hit))
				}
			}
		}
	}

	rootSet := make(map[string]bool, len(roots))
	for _, r := range roots {
		rootSet[r] = true
	}

	// Build rewritten productions per root and merge cleanly without mutating
	// standalone root rules when later roots or call sites specialize.
	lowerer := &lalrLowerer{
		g:              work,
		origByName:     origWork.ByName,
		roots:          roots,
		rootSet:        rootSet,
		lrByRoot:       lrByRoot,
		inClosure:      inClosure,
		exprSpecs:      exprSpecs,
		listRules:      listRules,
		isCyclic:       isCyclic,
		variants:       make(map[string][]ntVariant),
		cyclicDone:     make(map[string]bool),
		visitingCyclic: make(map[string]bool),
		visitingRoots:  make(map[string]bool),
	}

	if err := lowerer.prepareContextualEntries(); err != nil {
		return nil, err
	}

	// 1. Validate and lower cyclic non-expr/non-list rules uniformly across ALL roots.
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil {
			continue
		}
		lowerer.lr = lr
		for _, nt := range lr.nts {
			if _, isExpr := exprSpecs[nt]; isExpr {
				continue
			}
			if _, isList := listRules[nt]; isList {
				continue
			}
			if !isCyclic[nt] {
				continue
			}
			if err := lowerer.lowerCyclicNT(nt); err != nil {
				return nil, err
			}
		}
	}

	// 2. Materialize every non-expr, non-list root under its own canonical name first,
	// so callers in other roots specialize to __ctx variants instead of overwriting it.
	for _, root := range roots {
		if err := lowerer.ensureRootCanonical(root); err != nil {
			return nil, err
		}
	}

	// 3. Lower non-expr/non-list children & terminal shifts inside expr atoms/tails and list rules.
	exprNames := make([]string, 0, len(exprSpecs))
	for name := range exprSpecs {
		exprNames = append(exprNames, name)
	}
	sort.Strings(exprNames)
	visitedAtoms := make(map[string]bool)
	for _, exprName := range exprNames {
		spec := exprSpecs[exprName]
		parentLHS := spec.Owner
		if parentLHS == "" {
			parentLHS = exprName
		}
		if spec.Atom != "" && !visitedAtoms[spec.Atom] {
			visitedAtoms[spec.Atom] = true
			if atomP := work.ByName[spec.Atom]; atomP != nil {
				if err := lowerer.ensureNonExprSubtreesFromExpr(parentLHS, spec.Atom, atomP); err != nil {
					return nil, err
				}
			}
		}
		for _, op := range spec.Ops {
			for i, alt := range op.TailAlts {
				if slices.Contains(op.aliasTails, i) {
					continue
				}
				if origin, helper := op.postfixHelperTails[i]; helper {
					if err := lowerer.ensurePostfixHelperTail(parentLHS, spec.Atom, origin.altIndex, alt[origin.helperRest:]); err != nil {
						return nil, err
					}
					continue
				}
				if err := lowerer.ensureNonExprSeqInExpr(parentLHS, spec.Atom, op.Token, alt); err != nil {
					return nil, err
				}
			}
		}
	}

	listNames := make([]string, 0, len(listRules))
	for name := range listRules {
		listNames = append(listNames, name)
	}
	sort.Strings(listNames)
	for _, listName := range listNames {
		spec := listRules[listName]
		var err error
		if spec.nullablePrefix != nil {
			err = lowerer.materializeNullablePrefixList(listName, &spec)
		} else {
			err = lowerer.ensureNonExprSubtreesFromList(listName, &spec)
		}
		if err != nil {
			return nil, err
		}
		listRules[listName] = spec
	}

	return lowerer.g, nil
}

type ntVariant struct {
	ruleName string
	sigKey   string
	alts     []Alternative
	hasEmpty bool
	emptyBlk []string
}

type lalrLowerer struct {
	g          *Grammar
	origByName map[string]*Production
	lr         *lrModel
	roots      []string
	rootSet    map[string]bool
	lrByRoot   map[string]*lrModel
	inClosure  map[string]bool
	exprSpecs  map[string]ExprSpec
	listRules  map[string]listSpec
	isCyclic   map[string]bool

	contextualEntries map[string][]entryFallback // expression or item -> admitted first-step changes
	listEntryItems    map[string]string          // list -> item when its only base is that item

	// variants maps canonical NT name -> slice of emitted rules (index 0 keeps canonical name).
	variants       map[string][]ntVariant
	cyclicDone     map[string]bool
	visitingCyclic map[string]bool
	visitingRoots  map[string]bool
	// acyclicMemo caches (root, entryState, ntName) -> emitted rule name.
	acyclicMemo map[acyclicCallKey]string
}

type acyclicCallKey struct {
	root       string
	entryState int
	ntName     string
}

func computeNonExprCycles(
	g *Grammar,
	reach []*Production,
	inClosure map[string]bool,
	exprSpecs map[string]ExprSpec,
	listRules map[string]listSpec,
) map[string]bool {
	adj := make(map[string][]string, len(reach))
	for _, p := range reach {
		if _, isE := exprSpecs[p.Name]; isE {
			continue
		}
		if _, isL := listRules[p.Name]; isL {
			continue
		}
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) == 0 && inClosure[sym.Name] {
					if _, isE := exprSpecs[sym.Name]; isE {
						continue
					}
					if _, isL := listRules[sym.Name]; isL {
						continue
					}
					adj[p.Name] = append(adj[p.Name], sym.Name)
				}
			}
		}
	}
	cyclic := make(map[string]bool)
	for _, p := range reach {
		if _, isE := exprSpecs[p.Name]; isE {
			continue
		}
		if _, isL := listRules[p.Name]; isL {
			continue
		}
		seen := map[string]bool{}
		var dfs func(string) bool
		dfs = func(cur string) bool {
			for _, nxt := range adj[cur] {
				if nxt == p.Name {
					return true
				}
				if !seen[nxt] {
					seen[nxt] = true
					if dfs(nxt) {
						return true
					}
				}
			}
			return false
		}
		if dfs(p.Name) {
			cyclic[p.Name] = true
		}
	}
	return cyclic
}

// entryFallback adds the source only to one original terminal step. The same
// emitted rule serves every entry state, with !source on the calls that lose
// this step to a direct shift.
type entryFallback struct {
	source   string
	altIndex int
}

func (l *lalrLowerer) prepareContextualEntries() error {
	l.contextualEntries = make(map[string][]entryFallback)
	l.listEntryItems = make(map[string]string)
	if len(l.g.FallbackMap) == 0 {
		return nil
	}

	items := make(map[string]bool)
	for name, spec := range l.listRules {
		if spec.closer != "" || len(spec.baseAlts) != 1 || len(spec.baseAlts[0]) != 1 ||
			len(spec.tails) != 1 || len(spec.tails[0]) != 2 {
			continue
		}
		item := spec.baseAlts[0][0]
		if !isSingleExprSelf(spec.tails[0][1], item.Name) {
			continue
		}
		separator, terminal := expandTerminalMembers(l.g, spec.tails[0][0])
		orig := l.origByName[item.Name]
		if !terminal || len(separator) != 1 || orig == nil || len(orig.Alternatives) != 1 ||
			len(orig.Alternatives[0].Symbols) == 0 {
			continue
		}
		if _, terminal := expandTerminalMembers(l.g, orig.Alternatives[0].Symbols[0]); !terminal {
			continue
		}
		l.listEntryItems[name] = item.Name
		items[item.Name] = true
	}

	for _, name := range slices.Sorted(maps.Keys(l.exprSpecs)) {
		for _, source := range slices.Sorted(maps.Keys(l.exprSpecs[name].contextualAtoms)) {
			fallback, err := l.bindContextualEntry(name, source, l.exprSpecs[name].contextualAtoms[source], true)
			if err != nil {
				return err
			}
			l.contextualEntries[name] = append(l.contextualEntries[name], fallback)
		}
	}
	sources := slices.Sorted(maps.Keys(l.g.FallbackMap))
	for _, name := range slices.Sorted(maps.Keys(items)) {
		for _, source := range sources {
			target := l.divergentItemFallback(name, source)
			if target == "" {
				continue
			}
			fallback, err := l.bindContextualEntry(name, source, target, false)
			if err != nil {
				return err
			}
			l.contextualEntries[name] = append(l.contextualEntries[name], fallback)
		}
	}
	for name, item := range l.listEntryItems {
		if len(l.contextualEntries[item]) != 0 {
			spec := l.listRules[name]
			spec.contextualItemEntry = true
			l.listRules[name] = spec
		}
	}
	return nil
}

// divergentItemFallback finds sources that sometimes shift the first terminal
// of a one-alternative item and sometimes lose that shift.
func (l *lalrLowerer) divergentItemFallback(name, source string) string {
	var target string
	blocked := false
	for _, root := range l.roots {
		lr := l.lrByRoot[root]
		rules := lr.ruleIndex[name]
		term, known := lr.termIndex[source]
		if len(rules) == 0 || !known {
			continue
		}
		rule := lr.rules[rules[0]]
		for state := range lr.states {
			if !slices.Contains(lr.states[state], lrItem{rule: rule.id}) {
				continue
			}
			action, hit := lr.actionAt(state, term)
			if !lr.actionShiftsSymbol(state, action, hit, rule.rhs[0]) {
				blocked = true
			} else if hit != term && target == "" {
				target = lr.termName(hit)
			}
		}
	}
	if blocked {
		return target
	}
	return ""
}

// bindContextualEntry proves the exact alternative and lookahead at every
// original LR occurrence before a shared expression or cyclic item is widened.
func (l *lalrLowerer) bindContextualEntry(name, source, target string, expression bool) (entryFallback, error) {
	fallback := entryFallback{source: source, altIndex: -1}
	p := l.origByName[name]
	pos := Pos{File: l.g.Filename, Line: p.Line, Col: p.Col}

	sawFallback := false
	for _, root := range l.roots {
		lr := l.lrByRoot[root]
		rules := lr.ruleIndex[name]
		if len(rules) == 0 {
			continue
		}
		sourceID, targetID := lr.termIndex[source], lr.termIndex[target]
		if lr.firstNT[lr.ntIndex[name]][sourceID] {
			return entryFallback{}, newSourceError(pos, "cannot preserve contextual %%fallback on %s at entry to %s from root %s where %s is already a declared entry token", source, name, root, source)
		}

		leadingRule := -1
		for _, rid := range rules {
			r := lr.rules[rid]
			if len(r.rhs) == 0 || (expression && lr.syms[r.rhs[len(r.rhs)-1]].name == name) {
				continue
			}
			if !slices.Contains(lr.syms[r.rhs[0]].members, targetID) {
				continue
			}
			if leadingRule != -1 {
				return entryFallback{}, newSourceError(r.rhsPos[0], "contextual %%fallback on %s has several possible entry steps in %s from root %s", source, name, root)
			}
			leadingRule = rid
		}
		if leadingRule == -1 {
			return entryFallback{}, newSourceError(pos, "cannot prove a direct entry step on %s for contextual %%fallback on %s in %s from root %s", target, source, name, root)
		}

		rule := lr.rules[leadingRule]
		if fallback.altIndex >= 0 && fallback.altIndex != rule.altIdx {
			return entryFallback{}, newSourceError(rule.rhsPos[0], "contextual %%fallback on %s changes the chosen entry alternative of %s under root %s", source, name, root)
		}
		fallback.altIndex = rule.altIdx
		for state := range lr.states {
			if !slices.Contains(lr.states[state], lrItem{rule: leadingRule}) {
				continue
			}
			action, hit := lr.actionAt(state, sourceID)
			if lr.shiftedSymbol(state, targetID, rule.rhs[0]) {
				if hit == targetID && lr.actionShiftsSymbol(state, action, hit, rule.rhs[0]) {
					sawFallback = true
					continue
				}
				if action.kind == actShift && hit == sourceID && l.canGuardContextualEntry(lr, state, name) {
					continue
				}
			}
			return entryFallback{}, newSourceError(rule.rhsPos[0],
				"cannot preserve contextual %%fallback on %s to %s at entry to %s from root %s (state %d, winning action %s)",
				source, target, name, root, state, lr.describeAction(state, action, hit))
		}
	}
	if !sawFallback {
		return entryFallback{}, newSourceError(pos, "no proved fallback shift on %s enters %s through %s", source, name, target)
	}
	return fallback, nil
}

// canGuardContextualEntry checks that each entrance uses an ordinary lowered
// call. A list's single item base can transfer its guard to the list entrance.
// A repeated tail, Pratt operand or standalone root has no such entrance guard.
func (l *lalrLowerer) canGuardContextualEntry(lr *lrModel, state int, name string) bool {
	found := false
	for _, it := range lr.states[state] {
		r := lr.rules[it.rule]
		if it.dot == len(r.rhs) {
			continue
		}
		sym := lr.syms[r.rhs[it.dot]]
		if sym.kind != lrSymNT || sym.name != name {
			continue
		}
		if r.lhs == name && it.dot == 0 {
			continue // LR closure through the lowered left-recursive step.
		}
		if _, expr := l.exprSpecs[r.lhs]; expr || r.lhsNT < 0 || !l.inClosure[r.lhs] {
			return false
		}
		if _, list := l.listRules[r.lhs]; list &&
			(it.dot != 0 || l.listEntryItems[r.lhs] != name || !l.canGuardContextualEntry(lr, state, r.lhs)) {
			return false
		}
		found = true
	}
	return found
}

// checkContextualListBoundary proves that a shared separator still leaves an
// unambiguous choice between another item and the caller's continuation.
func checkContextualListBoundary(name string, roots []string, lrByRoot map[string]*lrModel) error {
	for _, root := range roots {
		lr := lrByRoot[root]
		rules := lr.ruleIndex[name]
		if len(rules) == 0 {
			continue
		}

		// Recover the original item and separator. Lowering may have
		// specialized the item name in the emitted list.
		itemFirst, separator := -1, -1
		for _, rid := range rules {
			r := lr.rules[rid]
			if len(r.rhs) == 0 {
				continue
			}
			first := lr.syms[r.rhs[0]]
			if len(r.rhs) == 3 && first.name == name && len(lr.syms[r.rhs[1]].members) == 1 {
				separator = lr.syms[r.rhs[1]].members[0]
			}
			if len(r.rhs) == 1 && first.kind == lrSymNT && len(lr.ruleIndex[first.name]) == 1 {
				item := lr.rules[lr.ruleIndex[first.name][0]]
				if len(item.rhs) > 0 && lr.syms[item.rhs[0]].kind != lrSymNT {
					itemFirst = item.rhs[0]
				}
			}
		}
		if len(rules) != 2 || itemFirst < 0 || separator < 0 {
			return newSourceError(lr.rules[rules[0]].lhsPos, "cannot prove the original separator and item of contextual list %s from root %s", name, root)
		}
		separatorName := lr.termName(separator)

		for state, items := range lr.states {
			for _, it := range items {
				r := lr.rules[it.rule]
				if r.lhs == name || r.lhsNT < 0 || it.dot >= len(r.rhs) {
					continue
				}
				sym := lr.syms[r.rhs[it.dot]]
				if sym.kind != lrSymNT || sym.name != name {
					continue
				}

				suffix := r.rhs[it.dot+1:]
				if len(suffix) == 0 || lr.syms[suffix[0]].kind == lrSymNT {
					return newSourceError(r.rhsPos[it.dot], "cannot prove caller %s leaves separator %s of contextual list %s from root %s", r.lhs, separatorName, name, root)
				}
				afterList := lr.transitions[state][sym.id]
				if !lr.shiftedSymbol(afterList, separator, suffix[0]) {
					continue
				}
				if len(suffix) == 1 || lr.syms[suffix[1]].kind == lrSymNT {
					return newSourceError(r.rhsPos[it.dot+1], "cannot preserve caller %s continuation after shared separator %s of contextual list %s from root %s", r.lhs, separatorName, name, root)
				}
				afterSeparator := lr.transitions[afterList][suffix[0]]
				for term := range lr.terms {
					if lr.shiftedSymbol(afterSeparator, term, suffix[1]) && lr.shiftedSymbol(afterSeparator, term, itemFirst) {
						return newSourceError(r.rhsPos[it.dot+2], "caller %s and contextual list %s both shift %s after separator %s from root %s", r.lhs, name, lr.termName(term), separatorName, root)
					}
				}
			}
		}
	}
	return nil
}

func (l *lalrLowerer) contextualEntryGuards(state int, name string) []string {
	if item := l.listEntryItems[name]; item != "" {
		name = item
	}
	var blocked []string
	for _, fallback := range l.contextualEntries[name] {
		rule := l.lr.rules[l.lr.ruleIndex[name][fallback.altIndex]]
		term := l.lr.termIndex[fallback.source]
		if !l.lr.shiftedSymbol(state, term, rule.rhs[0]) {
			blocked = append(blocked, fallback.source)
		}
	}
	return blocked
}

func (l *lalrLowerer) ensureRootCanonical(ntName string) error {
	if !l.rootSet[ntName] || len(l.variants[ntName]) > 0 {
		return nil
	}
	if _, isE := l.exprSpecs[ntName]; isE {
		return nil
	}
	if _, isL := l.listRules[ntName]; isL {
		return nil
	}
	if l.isCyclic[ntName] {
		return l.lowerCyclicNT(ntName)
	}
	if l.visitingRoots[ntName] {
		return nil
	}
	lr := l.lrByRoot[ntName]
	if lr == nil {
		return nil
	}
	l.visitingRoots[ntName] = true
	defer delete(l.visitingRoots, ntName)

	savedLR := l.lr
	l.lr = lr
	_, _, err := l.lowerAcyclicNTAt(0, ntName, true)
	l.lr = savedLR
	return err
}

func (l *lalrLowerer) resolveAcyclicChildAt(cur int, childName string, call lrItem) (string, []string, error) {
	if err := l.ensureRootCanonical(childName); err != nil {
		return "", nil, err
	}
	canMatch, entryGuards, err := l.tryReuseCanonicalWithEntryGuard(cur, childName, call)
	if err != nil {
		return "", nil, err
	}
	if canMatch {
		return childName, entryGuards, nil
	}
	specName, _, err := l.lowerAcyclicNTAt(cur, childName, false)
	if err != nil {
		return "", nil, err
	}
	return specName, nil, nil
}

type listEntryKey struct {
	state int
	item  lrItem
}

type listEntryWitness struct {
	state      int
	reductions uint64
}

// withPrefix adds the reductions already taken before this trace.
func (w listEntryWitness) withPrefix(reductions uint64) listEntryWitness {
	// A memoized chain can represent many uses of the same empty helper.
	w.reductions += min(reductions, math.MaxUint64-w.reductions)
	return w
}

func (w *listEntryWitness) keepFurthest(candidate listEntryWitness) {
	if candidate.reductions > w.reductions {
		*w = candidate
	}
}

type listEntryResult struct {
	action  lrActionKind
	witness listEntryWitness
	rules   map[int]bool // rules required by a successful proof
}

type listEntryProof struct {
	lr          *lrModel
	term        int
	active      map[int]bool
	memo        map[listEntryKey]listEntryResult
	evaluations int // item paths walked, excluding memo hits
}

func newListEntryProof(lr *lrModel, term int) *listEntryProof {
	return &listEntryProof{lr: lr, term: term, active: make(map[int]bool), memo: make(map[listEntryKey]listEntryResult)}
}

// reducesIntoListEntry follows the original base on one lookahead. When
// the base is empty, a shift must come from an original tail after the goto.
func (proof *listEntryProof) reducesIntoListEntry(state int, list lrSym) (bool, int) {
	lr := proof.lr
	witness := listEntryWitness{state: state}
	for _, rid := range lr.ruleIndex[list.name] {
		rule := lr.rules[rid]
		if len(rule.rhs) != 0 && rule.rhs[0] == list.id {
			continue
		}
		result := proof.traceListEntryRule(state, rule, 0)
		witness.keepFurthest(result.witness)
		switch result.action {
		case actShift:
			return true, witness.state
		case actReduce:
			next, ok := lr.transitions[state][list.id]
			if !ok {
				return false, witness.state
			}
			base := listEntryWitness{state: next, reductions: 1}.withPrefix(result.witness.reductions)
			witness.keepFurthest(base)
			for _, tailID := range lr.ruleIndex[list.name] {
				tail := lr.rules[tailID]
				if len(tail.rhs) <= 1 || tail.rhs[0] != list.id {
					continue
				}
				result := proof.traceListEntryRule(next, tail, 1)
				witness.keepFurthest(result.witness.withPrefix(base.reductions))
				if result.action == actShift {
					return true, witness.state
				}
			}
			return false, witness.state
		}
	}
	return false, witness.state
}

func (lr *lrModel) shiftsThroughListChild(state int, name string, term int) bool {
	proof := newListEntryProof(lr, term)
	for _, rid := range lr.ruleIndex[name] {
		if proof.traceListEntryRule(state, lr.rules[rid], 0).action == actShift {
			return true
		}
	}
	return false
}

// traceListEntryRule checks one original item path until it shifts the
// lookahead or completes without consuming it. Evaluate each state and
// item once per lookahead proof. A cached success must still obey the
// rule-reentry check in the current stack. A failed trace stays unproved.
func (proof *listEntryProof) traceListEntryRule(state int, rule lrRule, dot int) listEntryResult {
	if proof.active[rule.id] {
		return listEntryResult{witness: listEntryWitness{state: state}}
	}
	key := listEntryKey{state, lrItem{rule: rule.id, dot: dot}}
	if result, ok := proof.memo[key]; ok {
		for rid := range result.rules {
			if proof.active[rid] {
				return listEntryResult{witness: listEntryWitness{state: state}}
			}
		}
		return result
	}
	proof.active[rule.id] = true
	proof.evaluations++
	result := proof.walkListEntryRule(state, rule, dot)
	delete(proof.active, rule.id)
	proof.memo[key] = result
	return result
}

// Each child reduction must finish the exact item before the caller can
// take its goto from the known state.
func (proof *listEntryProof) walkListEntryRule(state int, rule lrRule, dot int) listEntryResult {
	lr := proof.lr
	position := listEntryWitness{state: state}
	furthest := position
	needed := map[int]bool{rule.id: true}

	for ; dot <= len(rule.rhs); dot++ {
		if !slices.Contains(lr.states[state], lrItem{rule: rule.id, dot: dot}) {
			break
		}
		action, hit := lr.actionAt(state, proof.term)
		if dot == len(rule.rhs) {
			if action.kind == actReduce && action.ruleID == rule.id {
				return listEntryResult{action: actReduce, witness: position, rules: needed}
			}
			break
		}
		symbol := lr.syms[rule.rhs[dot]]
		if symbol.kind != lrSymNT {
			if lr.actionShiftsSymbol(state, action, hit, symbol.id) {
				return listEntryResult{action: actShift, witness: position, rules: needed}
			}
			break
		}
		var reduced listEntryResult
		for _, childID := range lr.ruleIndex[symbol.name] {
			child := proof.traceListEntryRule(state, lr.rules[childID], 0)
			progress := child.witness.withPrefix(position.reductions)
			furthest.keepFurthest(progress)
			if child.action == actShift {
				maps.Copy(needed, child.rules)
				return listEntryResult{action: actShift, witness: progress, rules: needed}
			}
			if child.action == actReduce {
				// A list tail can use this same empty reduction before
				// shifting. Keep checking the child's other item paths.
				reduced = child
			}
		}
		next, ok := lr.transitions[state][symbol.id]
		if reduced.action != actReduce || !ok {
			break
		}
		maps.Copy(needed, reduced.rules)
		state = next
		reductions := reduced.witness.withPrefix(position.reductions).reductions
		position = listEntryWitness{state: next, reductions: 1}.withPrefix(reductions)
		furthest.keepFurthest(position)
	}
	return listEntryResult{witness: furthest}
}

type matchedRuleOccurrence struct {
	lr        *lrModel
	rule      lrRule
	startSt   int
	prefixLen int
}

func (l *lalrLowerer) rhsSymMatchesInParent(lr *lrModel, sid int, sym RHSSymbol, parentLHS, exprAtom string) bool {
	s := lr.syms[sid]
	if members := multiterminalMembers(l.g, sym); len(members) > 0 {
		return s.kind == lrSymMulti && s.name == strings.Join(members, "|")
	}
	if s.name == sym.Name {
		return true
	}
	// Expression atoms (`expr__atom`) and split-precedence cutoffs (`expr__min_*`)
	// stand in for recursive `expr` occurrences in the original LR rules.
	if parentLHS != "" && exprAtom != "" && s.name == parentLHS {
		if sym.Name == exprAtom || l.exprSpecs[sym.Name].Atom == exprAtom {
			return true
		}
	}
	return false
}

func (l *lalrLowerer) ensureNonExprSubtreesFromExpr(exprName, exprAtom string, atomP *Production) error {
	for altIdx := range atomP.Alternatives {
		alt := &atomP.Alternatives[altIdx]
		if err := l.resolveChildSeqInParentRules(exprName, exprAtom, alt.Symbols, func(lr *lrModel, r lrRule, origReal []RHSSymbol) (int, bool) {
			if len(r.rhs) != len(origReal) {
				return 0, false
			}
			for i := range origReal {
				if !l.rhsSymMatchesInParent(lr, r.rhs[i], origReal[i], exprName, exprAtom) {
					return 0, false
				}
			}
			return 0, true
		}, fmt.Sprintf("expression atom in %s", exprName)); err != nil {
			return err
		}
	}
	return nil
}

func (l *lalrLowerer) ensureNonExprSeqInExpr(exprName, exprAtom, leadTok string, syms []RHSSymbol) error {
	return l.resolveChildSeqInParentRules(exprName, exprAtom, syms, func(lr *lrModel, r lrRule, origReal []RHSSymbol) (int, bool) {
		if len(r.rhs) != 2+len(origReal) || lr.syms[r.rhs[0]].name != exprName {
			return 0, false
		}
		// Verify leadTok is among r.rhs[1] terminal members and remaining suffix matches origReal.
		s1 := lr.syms[r.rhs[1]]
		hasLead := false
		if tid, ok := lr.termIndex[leadTok]; ok {
			for _, mem := range s1.members {
				if mem == tid {
					hasLead = true
					break
				}
			}
		}
		if !hasLead {
			return 0, false
		}
		for i := range origReal {
			if !l.rhsSymMatchesInParent(lr, r.rhs[2+i], origReal[i], exprName, exprAtom) {
				return 0, false
			}
		}
		return 2, true
	}, fmt.Sprintf("expression tail in %s", exprName))
}

func (l *lalrLowerer) ensurePostfixHelperTail(exprName, exprAtom string, altIndex int, syms []RHSSymbol) error {
	return l.resolveChildSeqInParentRules(exprName, exprAtom, syms, func(_ *lrModel, r lrRule, _ []RHSSymbol) (int, bool) {
		return 2, r.altIdx == altIndex
	}, fmt.Sprintf("postfix helper tail in %s", exprName))
}

func (l *lalrLowerer) ensureNonExprSubtreesFromList(listName string, spec *listSpec) error {
	for i := range spec.baseAlts {
		if err := l.resolveChildSeqInParentRules(listName, "", spec.baseAlts[i], func(lr *lrModel, r lrRule, origReal []RHSSymbol) (int, bool) {
			if len(r.rhs) != len(origReal) {
				return 0, false
			}
			for j := range origReal {
				if !l.rhsSymMatchesInParent(lr, r.rhs[j], origReal[j], "", "") {
					return 0, false
				}
			}
			return 0, true
		}, fmt.Sprintf("list base in %s", listName)); err != nil {
			return err
		}
	}
	for i := range spec.tails {
		if err := l.resolveChildSeqInParentRules(listName, "", spec.tails[i], func(lr *lrModel, r lrRule, origReal []RHSSymbol) (int, bool) {
			if len(r.rhs) != 1+len(origReal) || lr.syms[r.rhs[0]].name != listName {
				return 0, false
			}
			for j := range origReal {
				if !l.rhsSymMatchesInParent(lr, r.rhs[1+j], origReal[j], "", "") {
					return 0, false
				}
			}
			return 1, true
		}, fmt.Sprintf("list tail in %s", listName)); err != nil {
			return err
		}
	}
	if p := l.g.ByName[listName]; p != nil {
		baseIdx, tailIdx := 0, 0
		for altIdx := range p.Alternatives {
			alt := &p.Alternatives[altIdx]
			if len(alt.Symbols) > 0 && len(alt.Symbols[0].Members) == 0 && alt.Symbols[0].Name == listName {
				if tailIdx < len(spec.tails) {
					updated := make([]RHSSymbol, 1+len(spec.tails[tailIdx]))
					updated[0] = alt.Symbols[0]
					copy(updated[1:], spec.tails[tailIdx])
					alt.Symbols = updated
					tailIdx++
				}
			} else if baseIdx < len(spec.baseAlts) {
				updated := make([]RHSSymbol, len(spec.baseAlts[baseIdx]))
				copy(updated, spec.baseAlts[baseIdx])
				alt.Symbols = updated
				baseIdx++
			}
		}
	}
	return nil
}

func (l *lalrLowerer) resolveChildSeqInParentRules(
	parentLHS string,
	exprAtom string,
	syms []RHSSymbol,
	matchRule func(lr *lrModel, r lrRule, origReal []RHSSymbol) (prefixLen int, ok bool),
	errContext string,
) error {
	var realIdx []int
	var origReal []RHSSymbol
	for idx, s := range syms {
		if symIsPureLookahead(s) {
			continue
		}
		realIdx = append(realIdx, idx)
		origReal = append(origReal, s)
	}
	if len(realIdx) == 0 {
		return nil
	}

	var occs []matchedRuleOccurrence
	for _, root := range l.roots {
		lr := l.lrByRoot[root]
		if lr == nil || len(lr.ruleIndex[parentLHS]) == 0 {
			continue
		}
		for _, rid := range lr.ruleIndex[parentLHS] {
			r := lr.rules[rid]
			prefixLen, ok := matchRule(lr, r, origReal)
			if !ok {
				continue
			}
			for st, items := range lr.states {
				for _, it := range items {
					if it.rule == rid && it.dot == 0 {
						occs = append(occs, matchedRuleOccurrence{
							lr:        lr,
							rule:      r,
							startSt:   st,
							prefixLen: prefixLen,
						})
					}
				}
			}
		}
	}

	savedLR := l.lr
	defer func() { l.lr = savedLR }()

	for kPos, symIdx := range realIdx {
		sym := &syms[symIdx]
		if len(sym.GuardNot) > 0 {
			continue
		}
		orig := origReal[kPos]
		if len(orig.Members) == 0 {
			if _, isE := l.exprSpecs[orig.Name]; isE || (exprAtom != "" && orig.Name == exprAtom) {
				continue
			}
			if _, isL := l.listRules[orig.Name]; isL {
				continue
			}
		}

		isNT := len(orig.Members) == 0 && l.inClosure[orig.Name]
		if len(occs) == 0 {
			if isNT {
				if err := l.ensureRootCanonical(orig.Name); err != nil {
					return err
				}
				if l.variants[orig.Name] == nil {
					if err := l.lowerCyclicNT(orig.Name); err != nil {
						return err
					}
				}
			}
			continue
		}

		var chosenTarget string
		var chosenGuards []string
		var chosenAcc []string
		foundMatch := false

		for _, occ := range occs {
			cur := occ.startSt
			okPath := true
			targetStep := occ.prefixLen + kPos
			for step := 0; step < targetStep; step++ {
				nxt, has := occ.lr.transitions[cur][occ.rule.rhs[step]]
				if !has {
					okPath = false
					break
				}
				cur = nxt
			}
			if !okPath {
				continue
			}

			l.lr = occ.lr
			sid := occ.rule.rhs[targetStep]
			lrSym := occ.lr.syms[sid]

			if lrSym.kind != lrSymNT {
				if _, hasNext := occ.lr.transitions[cur][sid]; !hasNext {
					return newSourceError(sym.Pos, "missing LR transition on %s in %s", lrSym.name, errContext)
				}
				acc := l.acceptedTermsForShift(cur, lrSym, occ.rule, targetStep)
				if len(acc) == 0 {
					return newSourceError(sym.Pos, "terminal %s in %s is overridden by Lemon conflict resolution", lrSym.name, errContext)
				}
				if !foundMatch {
					foundMatch = true
					chosenAcc = acc
				} else if !stringsEqualSlice(chosenAcc, acc) {
					return newSourceError(sym.Pos, "terminal %s in %s has context-dependent Lemon behavior across LR states", lrSym.name, errContext)
				}
				continue
			}

			name := orig.Name
			call := lrItem{rule: occ.rule.id, dot: targetStep}
			var tName string
			var guards []string
			if l.isCyclic[name] {
				if err := l.lowerCyclicNT(name); err != nil {
					return err
				}
				blkFirst, safeAtEntry := l.blockedFirstAtCall(cur, name, call)
				if !safeAtEntry {
					return newSourceError(sym.Pos, "nullable recursive child %s conflict in %s", name, errContext)
				}
				tName = name
				guards = blkFirst
			} else {
				var err error
				tName, guards, err = l.resolveAcyclicChildAt(cur, name, call)
				if err != nil {
					return err
				}
			}
			if kPos == 0 && l.listRules[parentLHS].reducingEntry {
				// The ordinary entry guard only sees a direct shift. A list
				// item can start after exact nullable reductions at this
				// base or tail occurrence.
				guards = l.removeProvedEntryGuards(cur, name, guards)
			}
			if l.listEntryItems[parentLHS] != name || occ.prefixLen != 0 {
				guards = append(guards, l.contextualEntryGuards(cur, name)...)
			}
			if !foundMatch {
				foundMatch = true
				chosenTarget = tName
				chosenGuards = guards
			} else if chosenTarget != tName || !stringsEqualSlice(chosenGuards, guards) {
				return newSourceError(sym.Pos, "child %s in %s has context-dependent Lemon behavior across LR states", name, errContext)
			}
		}

		if !foundMatch {
			continue
		}
		if isNT {
			sym.Name = chosenTarget
			if len(chosenGuards) > 0 {
				sym.GuardNot = chosenGuards
			}
		} else {
			sym.Accepted = chosenAcc
		}
	}
	return nil
}

// lowerCyclicNT validates that cyclic (or multi-state-shared) production nt has
// uniform step/reduction behavior across every LR state containing `[nt -> . ...]`
// across ALL roots in l.lrByRoot, and emits its rewritten canonical production if sound.
func (l *lalrLowerer) lowerCyclicNT(ntName string) error {
	if l.cyclicDone[ntName] || l.visitingCyclic[ntName] {
		return nil
	}
	origP := l.origByName[ntName]
	if origP == nil {
		return nil
	}
	l.visitingCyclic[ntName] = true
	defer delete(l.visitingCyclic, ntName)

	savedLR := l.lr
	defer func() { l.lr = savedLR }()

	var canonicalSig string
	var canonicalAlts []Alternative
	foundAny := false

	for _, root := range l.roots {
		lr := l.lrByRoot[root]
		if lr == nil || len(lr.ruleIndex[ntName]) == 0 {
			continue
		}
		l.lr = lr
		for st, items := range lr.states {
			hasEntry := false
			for _, it := range items {
				r := lr.rules[it.rule]
				if r.lhs == ntName && it.dot == 0 {
					hasEntry = true
					break
				}
			}
			if !hasEntry {
				continue
			}
			alts, sig, _, _, err := l.traceNTAt(st, ntName, true)
			if err != nil {
				return err
			}
			if !foundAny {
				foundAny = true
				canonicalSig = sig
				canonicalAlts = alts
			} else if sig != canonicalSig {
				return newSourceError(
					Pos{File: l.g.Filename, Line: origP.Line, Col: origP.Col},
					"recursive or shared rule %s has context-dependent Lemon conflict or %%fallback across LR states",
					ntName,
				)
			}
		}
	}
	if !foundAny {
		return nil
	}

	l.cyclicDone[ntName] = true
	l.variants[ntName] = []ntVariant{{ruleName: ntName, sigKey: canonicalSig, alts: canonicalAlts}}
	l.g.ByName[ntName].Alternatives = canonicalAlts
	return nil
}

// lowerAcyclicNTAt traces and lowers acyclic nonterminal ntName when entered at
// entryState. When isRoot is false and ntName is a root or already has variants,
// existing variants keep canonical names and diverging callers receive __ctx copies.
func (l *lalrLowerer) lowerAcyclicNTAt(entryState int, ntName string, isRoot bool) (ruleName string, entryBlocked []string, err error) {
	if l.acyclicMemo == nil {
		l.acyclicMemo = make(map[acyclicCallKey]string)
	}
	if !isRoot {
		if err := l.ensureRootCanonical(ntName); err != nil {
			return "", nil, err
		}
	}
	key := acyclicCallKey{root: l.lr.root, entryState: entryState, ntName: ntName}
	if cached, ok := l.acyclicMemo[key]; ok {
		return cached, nil, nil
	}

	alts, sig, _, _, err := l.traceNTAt(entryState, ntName, false)
	if err != nil {
		return "", nil, err
	}

	existing := l.variants[ntName]
	for _, v := range existing {
		if v.sigKey == sig {
			l.acyclicMemo[key] = v.ruleName
			return v.ruleName, nil, nil
		}
	}

	if len(existing) == 0 {
		l.variants[ntName] = append(l.variants[ntName], ntVariant{
			ruleName: ntName,
			sigKey:   sig,
			alts:     alts,
		})
		l.g.ByName[ntName].Alternatives = alts
		l.acyclicMemo[key] = ntName
		return ntName, nil, nil
	}
	if isRoot {
		p := l.origByName[ntName]
		return "", nil, newSourceError(
			Pos{File: l.g.Filename, Line: p.Line, Col: p.Col},
			"root %s has conflicting lowering variants across roots",
			ntName,
		)
	}

	// Allocate context-specialized production name `<nt>__ctx_<n>`.
	specName := addSynthProd(l.g, fmt.Sprintf("%s__ctx_%d", ntName, len(existing)+1), l.origByName[ntName].Line, alts)
	l.variants[ntName] = append(l.variants[ntName], ntVariant{
		ruleName: specName,
		sigKey:   sig,
		alts:     alts,
	})
	l.acyclicMemo[key] = specName
	return specName, nil, nil
}

// traceNTAt traces every alternative of ntName starting at entryState in l.lr.
// Returns (rewrittenAlts, signatureKey, hasEmpty, emptyBlockedReduces, error).
func (l *lalrLowerer) traceNTAt(entryState int, ntName string, shallowCyclic bool) ([]Alternative, string, bool, []string, error) {
	p := l.origByName[ntName]
	ruleIDs := l.lr.ruleIndex[ntName]
	if p == nil || len(ruleIDs) != len(p.Alternatives) {
		if gp := l.g.ByName[ntName]; gp != nil {
			return gp.Alternatives, "orig", false, nil, nil
		}
		return nil, "orig", false, nil, nil
	}

	var outAlts []Alternative
	var sigParts []string
	var emptyBlkAll []string
	hasEmpty := false

	for altIdx, origAlt := range p.Alternatives {
		rid := ruleIDs[altIdx]
		r := l.lr.rules[rid]
		cur := entryState
		dead := false
		var newSyms []RHSSymbol
		var altSig []string

		for k, sym := range origAlt.Symbols {
			sid := r.rhs[k]
			lrSym := l.lr.syms[sid]
			nextSt, hasTrans := l.lr.transitions[cur][sid]
			if !hasTrans {
				return nil, "", false, nil, newSourceError(sym.Pos, "missing LR transition on %s in %s", lrSym.name, ntName)
			}

			if lrSym.kind != lrSymNT {
				acc := l.acceptedTermsForShift(cur, lrSym, r, k)
				if len(acc) == 0 {
					// Step overridden by S/R reduction or explicit error in cur.
					dead = true
					break
				}
				ns := sym
				// Check whether acc differs from original terminal/class/multi members.
				ns.Accepted = acc
				newSyms = append(newSyms, ns)
				altSig = append(altSig, "T["+strings.Join(acc, "|")+"]")
				cur = nextSt
				continue
			}

			childName := sym.Name
			if _, isE := l.exprSpecs[childName]; isE {
				sym.GuardNot = append(sym.GuardNot, l.contextualEntryGuards(cur, childName)...)
				newSyms = append(newSyms, sym)
				altSig = append(altSig, "E["+childName+"]/!"+strings.Join(sym.GuardNot, ","))
				cur = nextSt
				continue
			}
			if _, isL := l.listRules[childName]; isL {
				sym.GuardNot = append(sym.GuardNot, l.contextualEntryGuards(cur, childName)...)
				newSyms = append(newSyms, sym)
				altSig = append(altSig, "L["+childName+"]/!"+strings.Join(sym.GuardNot, ","))
				cur = nextSt
				continue
			}

			// Child nonterminal: check blocked entry FIRST tokens at cur.
			call := lrItem{rule: r.id, dot: k}
			if shallowCyclic {
				blkFirst, safeAtEntry := l.blockedFirstAtCall(cur, childName, call)
				if !safeAtEntry {
					return nil, "", false, nil, newSourceError(sym.Pos, "nullable child conflict entering %s inside recursive rule %s", childName, ntName)
				}
				var targetName string
				var guardNot []string
				if l.isCyclic[childName] {
					if childName != ntName {
						if err := l.lowerCyclicNT(childName); err != nil {
							return nil, "", false, nil, err
						}
					}
					targetName = childName
					guardNot = blkFirst
				} else {
					var err error
					targetName, guardNot, err = l.resolveAcyclicChildAt(cur, childName, call)
					if err != nil {
						return nil, "", false, nil, err
					}
				}
				guardNot = append(guardNot, l.contextualEntryGuards(cur, childName)...)
				ns := sym
				ns.Name = targetName
				if len(guardNot) > 0 {
					ns.GuardNot = guardNot
				}
				newSyms = append(newSyms, ns)
				altSig = append(altSig, fmt.Sprintf("C(%s)!%s", targetName, strings.Join(guardNot, ",")))
				cur = nextSt
				continue
			}

			// Acyclic rule calling childName: preserve canonical name with !guard or specialize.
			var targetName string
			var guardNot []string
			if l.isCyclic[childName] {
				if err := l.lowerCyclicNT(childName); err != nil {
					return nil, "", false, nil, err
				}
				blkFirst, safeAtEntry := l.blockedFirstAtCall(cur, childName, call)
				if !safeAtEntry {
					return nil, "", false, nil, newSourceError(sym.Pos, "nullable recursive child %s conflict at %s", childName, ntName)
				}
				targetName = childName
				guardNot = blkFirst
			} else {
				var err error
				targetName, guardNot, err = l.resolveAcyclicChildAt(cur, childName, call)
				if err != nil {
					return nil, "", false, nil, err
				}
			}

			guardNot = append(guardNot, l.contextualEntryGuards(cur, childName)...)
			ns := sym
			ns.Name = targetName
			if len(guardNot) > 0 {
				ns.GuardNot = guardNot
			}
			newSyms = append(newSyms, ns)
			altSig = append(altSig, fmt.Sprintf("N(%s)!%s", targetName, strings.Join(guardNot, ",")))
			cur = nextSt
		}

		if dead {
			continue
		}

		// Compute blocked reductions at end state cur for rule rid.
		blkRed, err := l.computeBlockedReduces(cur, r)
		if err != nil {
			return nil, "", false, nil, err
		}

		if len(newSyms) == 0 {
			hasEmpty = true
			emptyBlkAll = append(emptyBlkAll, blkRed...)
		}

		na := origAlt
		na.Symbols = newSyms
		na.EndGuardNot = blkRed
		outAlts = append(outAlts, na)
		sigParts = append(sigParts, fmt.Sprintf("A%d[%s]/!%s", altIdx, strings.Join(altSig, " "), strings.Join(blkRed, ",")))
	}

	if len(outAlts) == 0 {
		// Wait: if ALL alternatives of ntName became dead in this context, emit an
		// unreachable sentinel / fail closed because the alternative should never match.
		return nil, "", false, nil, newSourceError(
			Pos{File: l.g.Filename, Line: p.Line, Col: p.Col},
			"all alternatives of %s are blocked by Lemon conflict resolution in this context",
			ntName,
		)
	}

	return outAlts, strings.Join(sigParts, "||"), hasEmpty, uniqueTokensInOrder(emptyBlkAll), nil
}

// acceptedTermsForShift preserves declared member order and sorts additions.
// A proved contextual first step uses the same members in every variant. Its
// caller guard enforces the states where Lemon shifts the source elsewhere.
func (l *lalrLowerer) acceptedTermsForShift(state int, sym lrSym, rule lrRule, position int) []string {
	var declared, extras []string
	for _, term := range sym.members {
		if l.lr.shiftedSymbol(state, term, sym.id) {
			declared = append(declared, l.lr.terms[term])
		}
	}

	for term, name := range l.lr.terms {
		if !slices.Contains(sym.members, term) && l.lr.shiftedSymbol(state, term, sym.id) {
			extras = append(extras, name)
		}
	}
	if position == 0 {
		for _, entry := range l.contextualEntries[rule.lhs] {
			if entry.altIndex == rule.altIdx && !slices.Contains(extras, entry.source) {
				extras = append(extras, entry.source)
			}
		}
	}
	sort.Strings(extras)
	return append(declared, extras...)
}

// Recheck an original call in a conversion with recursive list items.
// A shared rule can enter through the proved item or a sibling alternative.
// Both need the winning shift at this state, including when the shared
// rule itself recurses.
func (l *lalrLowerer) blockedFirstAtCall(cur int, child string, call lrItem) ([]string, bool) {
	guards, safe := l.computeBlockedFirst(cur, child)
	lr := l.lr
	if !lr.hasRecursivePrefixItems || len(guards) == 0 || !slices.Contains(lr.states[cur], call) {
		return guards, safe
	}
	guards = l.removeProvedEntryGuards(cur, child, guards)
	// A cyclic child uses one shared rule. If a guarded lookahead starts
	// with a reduction, masking the child could also mask its empty return.
	if len(guards) > 0 && l.isCyclic[child] && lr.nullable[lr.ntIndex[child]] {
		for _, token := range guards {
			if lr.effective[cur][lr.termIndex[token]].kind == actReduce {
				return guards, false
			}
		}
	}
	return guards, safe
}

func (l *lalrLowerer) removeProvedEntryGuards(cur int, child string, guards []string) []string {
	return slices.DeleteFunc(guards, func(token string) bool {
		return l.lr.shiftsThroughListChild(cur, child, l.lr.termIndex[token])
	})
}

// computeBlockedFirst computes which terminals in FIRST(childNT) are prevented
// from shifting/entering childNT at state cur (e.g. due to an external S/R reduce
// overriding childNT's entry shift). safeAtEntry reports whether prepending `!guard`
// at the call site is sound (false if childNT is nullable and an empty branch reduces
// cleanly on a blocked FIRST token).
func (l *lalrLowerer) computeBlockedFirst(cur int, childName string) ([]string, bool) {
	ntID, ok := l.lr.ntIndex[childName]
	if !ok {
		return nil, true
	}
	var blocked []string
	safe := true
	for t := 0; t < len(l.lr.terms); t++ {
		if !l.lr.firstNT[ntID][t] {
			continue
		}
		act := l.lr.effective[cur][t]
		// Entering childNT succeeds on t iff effective action is SHIFT into some item
		// initiated by childNT (which is any SHIFT on t, because SSCONFLICT was already
		// rejected — wait: what if t shifted externally vs into childNT? SSCONFLICT forbids
		// distinct states shifting the same t, so if t in FIRST(childNT), SHIFT(t) MUST shift
		// childNT!). Only actReduce (external) or actError (or actNone) blocks childNT!
		// Wait: EXCEPT what if t ALSO triggers a %fallback shift into an external symbol
		// rather than childNT (when childNT was overridden)? Check act.kind != actShift
		// or actShift does not advance any childNT rule item!
		entersChild := false
		if act.kind == actReduce {
			entersChild = l.entersNullablePrefixList(childName, t, act)
			if !entersChild && l.mayStartWithNullablePrefixList(childName, t) {
				// An unproved reduction chain could still enter a lowered
				// list. A negative guard would silently drop that path.
				safe = false
			} else if !entersChild && l.mayStartWithReducingList(childName) {
				// The shift can belong to the item or to the caller after
				// the list reduces empty. Prove it from this caller's item.
				entersChild = l.lr.shiftsThroughListChild(cur, childName, t)
				safe = safe && entersChild
			}
		}
		if act.kind == actShift {
			// Check whether target state contains dot>=1 of a rule whose root or initial chain belongs to childName,
			// OR any item in cur with dot==0 for childName (or transitive) has dot sym containing t!
			for _, it := range l.lr.states[cur] {
				r := l.lr.rules[it.rule]
				if it.dot == 0 && l.ntCanStartRule(childName, r.lhs) && len(r.rhs) > 0 {
					firstSym := l.lr.syms[r.rhs[0]]
					if firstSym.kind != lrSymNT && l.lr.transitions[cur][firstSym.id] == act.nextState {
						entersChild = true
						break
					}
				}
			}
		}
		if !entersChild {
			blocked = append(blocked, l.lr.terms[t])
		}
	}
	sort.Strings(blocked)

	if l.lr.nullable[ntID] && len(blocked) > 0 {
		// Prepending !T before a nullable nonterminal kills its empty branch too.
		// Check whether childName actually reduces on any token in blocked!
		for _, rid := range l.lr.ruleIndex[childName] {
			for _, bt := range blocked {
				ti := l.lr.termIndex[bt]
				if l.lr.effective[cur][ti].equal(lrAction{kind: actReduce, ruleID: rid}) {
					safe = false
					break
				}
			}
		}
	}
	return blocked, safe
}

func (l *lalrLowerer) mayStartWithReducingList(child string) bool {
	for name, spec := range l.listRules {
		if spec.reducingEntry && l.ntCanStartRule(child, name) {
			return true
		}
	}
	return false
}

func (l *lalrLowerer) ntCanStartRule(outerNT, innerNT string) bool {
	if outerNT == innerNT {
		return true
	}
	seen := map[string]bool{outerNT: true}
	queue := []string{outerNT}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, rid := range l.lr.ruleIndex[cur] {
			r := l.lr.rules[rid]
			for _, sid := range r.rhs {
				s := l.lr.syms[sid]
				if s.kind != lrSymNT {
					break
				}
				if s.name == innerNT {
					return true
				}
				if !seen[s.name] {
					seen[s.name] = true
					queue = append(queue, s.name)
				}
				if !l.lr.nullable[s.ntID] {
					break
				}
			}
		}
	}
	return false
}

// tryReuseCanonicalWithEntryGuard checks whether childName ALREADY has its
// original unspecialized definition registered (from an earlier call site) AND
// differs at entryState `cur` ONLY by blocking some non-nullable FIRST tokens
// at entry (and zero internal step or end-guard differences). If so, returns
// `(true, blockedFirstTokens, nil)` so the call site emits `!T childName` and
// preserves the original rule name `childName`!
func (l *lalrLowerer) tryReuseCanonicalWithEntryGuard(cur int, childName string, call lrItem) (bool, []string, error) {
	if err := l.ensureRootCanonical(childName); err != nil {
		return false, nil, err
	}
	blkFirst, safeAtEntry := l.blockedFirstAtCall(cur, childName, call)
	if !safeAtEntry || len(blkFirst) == 0 {
		return false, nil, nil
	}
	if lr := l.lr; lr.hasRecursivePrefixItems && lr.nullable[lr.ntIndex[childName]] {
		// A guard on the whole child can also hide a valid empty return.
		// Leave this case to context-specific lowering.
		return false, nil, nil
	}
	canonList := l.variants[childName]
	if len(canonList) == 0 {
		origP := l.origByName[childName]
		if origP == nil {
			return false, nil, nil
		}
		// Pre-populate canonical unguarded variant from another clean caller if present.
		for otherSt, items := range l.lr.states {
			if otherSt == cur {
				continue
			}
			isCleanCaller := false
			for _, it := range items {
				if l.lr.rules[it.rule].lhs == childName && it.dot == 0 {
					otherBlk, _ := l.computeBlockedFirst(otherSt, childName)
					if len(otherBlk) == 0 {
						isCleanCaller = true
						break
					}
				}
			}
			if isCleanCaller {
				if _, _, err := l.lowerAcyclicNTAt(otherSt, childName, false); err != nil {
					return false, nil, err
				}
				canonList = l.variants[childName]
				break
			}
		}
	}

	if len(canonList) == 0 {
		return false, nil, nil
	}
	canon := canonList[0]
	// Check if traced(cur) == canon.alts filtered by !blkFirst.
	traced, _, _, _, err := l.traceNTAt(cur, childName, false)
	if err != nil {
		return false, nil, err
	}
	blkSet := map[string]bool{}
	for _, b := range blkFirst {
		blkSet[b] = true
	}
	var filtered []Alternative
	for _, ca := range canon.alts {
		if len(ca.Symbols) == 0 {
			continue
		}
		s0 := ca.Symbols[0]
		if len(s0.GuardNot) == 0 && len(s0.Accepted) == 1 && blkSet[s0.Accepted[0]] {
			continue
		}
		filtered = append(filtered, ca)
	}
	if altsEquivalent(filtered, traced) {
		return true, blkFirst, nil
	}
	return false, nil, nil
}

func altsEquivalent(a, b []Alternative) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		sa, sb := a[i].Symbols, b[i].Symbols
		if len(sa) != len(sb) || !stringsEqualSlice(a[i].EndGuardNot, b[i].EndGuardNot) {
			return false
		}
		for j := range sa {
			if sa[j].Name != sb[j].Name ||
				!stringsEqualSlice(sa[j].Members, sb[j].Members) ||
				!stringsEqualSlice(sa[j].GuardNot, sb[j].GuardNot) ||
				!stringsEqualSlice(sa[j].Accepted, sb[j].Accepted) {
				return false
			}
		}
	}
	return true
}

func stringsEqualSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// computeBlockedReduces combines proved shared-item guards with tokens that
// expect a rule's reduction but select another original action.
func (l *lalrLowerer) computeBlockedReduces(endSt int, r lrRule) ([]string, error) {
	blocked := slices.Clone(l.lr.prefixItemEndGuards[r.id])
	for t := 0; t <= l.lr.termEOF; t++ {
		if !l.lr.reductionBlocked(endSt, r, t) {
			continue
		}
		if t == l.lr.termEOF {
			return nil, newSourceError(r.lhsPos, "cannot lower Lemon conflict on end-of-input ($eof) in production %s", r.lhs)
		}
		blocked = append(blocked, l.lr.terms[t])
	}
	sort.Strings(blocked)
	return slices.Compact(blocked), nil
}
