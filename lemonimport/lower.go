package lemonimport

import (
	"fmt"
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
	reach, inClosure := computeClosureOrdered(work, roots)

	// Identify nonterminals outside exprSpecs/listRules and compute cyclic SCCs.
	isCyclic := computeNonExprCycles(work, reach, inClosure, exprSpecs, listRules)

	// Repetition cannot encode blocked list entry tokens or reductions.
	for _, root := range roots {
		lr := lrByRoot[root]
		if lr == nil {
			continue
		}
		for st, items := range lr.states {
			for _, it := range items {
				r := lr.rules[it.rule]
				if it.dot >= len(r.rhs) {
					if _, isList := listRules[r.lhs]; isList {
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
				if _, isList := listRules[sym.name]; !isList {
					continue
				}
				for t := 0; t < len(lr.terms); t++ {
					if lr.firstNT[sym.ntID][t] {
						act := lr.effective[st][t]
						if act.kind == actReduce || act.kind == actError {
							return nil, newSourceError(r.lhsPos, "caller %s conflicts with entering list rule %s on token %s", r.lhs, sym.name, lr.terms[t])
						}
					}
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
			for _, alt := range op.TailAlts {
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
		if err := lowerer.ensureNonExprSubtreesFromList(listName, &spec); err != nil {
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

func (l *lalrLowerer) resolveAcyclicChildAt(cur int, childName string) (string, []string, error) {
	if err := l.ensureRootCanonical(childName); err != nil {
		return "", nil, err
	}
	canMatch, entryGuards, err := l.tryReuseCanonicalWithEntryGuard(cur, childName)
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
				nextSt, hasNext := occ.lr.transitions[cur][sid]
				if !hasNext {
					return newSourceError(sym.Pos, "missing LR transition on %s in %s", lrSym.name, errContext)
				}
				acc := l.acceptedTermsForShift(cur, lrSym, nextSt)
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
			var tName string
			var guards []string
			if l.isCyclic[name] {
				if err := l.lowerCyclicNT(name); err != nil {
					return err
				}
				blkFirst, safeAtEntry := l.computeBlockedFirst(cur, name)
				if !safeAtEntry {
					return newSourceError(sym.Pos, "nullable recursive child %s conflict in %s", name, errContext)
				}
				tName = name
				guards = blkFirst
			} else {
				var err error
				tName, guards, err = l.resolveAcyclicChildAt(cur, name)
				if err != nil {
					return err
				}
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
				acc := l.acceptedTermsForShift(cur, lrSym, nextSt)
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
				newSyms = append(newSyms, sym)
				altSig = append(altSig, "E["+childName+"]")
				cur = nextSt
				continue
			}
			if _, isL := l.listRules[childName]; isL {
				newSyms = append(newSyms, sym)
				altSig = append(altSig, "L["+childName+"]")
				cur = nextSt
				continue
			}

			// Child nonterminal: check blocked entry FIRST tokens at cur.
			if shallowCyclic {
				blkFirst, safeAtEntry := l.computeBlockedFirst(cur, childName)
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
					targetName, guardNot, err = l.resolveAcyclicChildAt(cur, childName)
					if err != nil {
						return nil, "", false, nil, err
					}
				}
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
				blkFirst, safeAtEntry := l.computeBlockedFirst(cur, childName)
				if !safeAtEntry {
					return nil, "", false, nil, newSourceError(sym.Pos, "nullable recursive child %s conflict at %s", childName, ntName)
				}
				targetName = childName
				guardNot = blkFirst
			} else {
				var err error
				targetName, guardNot, err = l.resolveAcyclicChildAt(cur, childName)
				if err != nil {
					return nil, "", false, nil, err
				}
			}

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

// acceptedTermsForShift returns all terminals in l.lr that perform ACT_SHIFT(nextSt)
// at state st, preserving declared member order first and sorted %fallback additions second.
func (l *lalrLowerer) acceptedTermsForShift(st int, lrSym lrSym, nextSt int) []string {
	isMember := make(map[int]bool, len(lrSym.members))
	var declaredOrdered []string
	for _, ti := range lrSym.members {
		isMember[ti] = true
		if act := l.lr.effective[st][ti]; act.kind == actShift && act.nextState == nextSt {
			declaredOrdered = append(declaredOrdered, l.lr.terms[ti])
		}
	}

	var fallbackExtras []string
	for t := 0; t < len(l.lr.terms); t++ {
		if isMember[t] {
			continue
		}
		if l.lr.effective[st][t].kind == actShift && l.lr.effective[st][t].nextState == nextSt {
			fallbackExtras = append(fallbackExtras, l.lr.terms[t])
		}
	}
	sort.Strings(fallbackExtras)
	return append(declaredOrdered, fallbackExtras...)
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

	safe := true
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
func (l *lalrLowerer) tryReuseCanonicalWithEntryGuard(cur int, childName string) (bool, []string, error) {
	if err := l.ensureRootCanonical(childName); err != nil {
		return false, nil, err
	}
	blkFirst, safeAtEntry := l.computeBlockedFirst(cur, childName)
	if !safeAtEntry || len(blkFirst) == 0 {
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

// computeBlockedReduces returns all terminal names t where rule r at state endSt
// expects/can reach caller after reducing r (via LALR(1) follow or caller fallback)
// yet effectiveAction(endSt, t) does NOT execute REDUCE(r).
func (l *lalrLowerer) computeBlockedReduces(endSt int, r lrRule) ([]string, error) {
	var blocked []string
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
	return blocked, nil
}
