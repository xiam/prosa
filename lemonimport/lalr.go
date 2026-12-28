package lemonimport

import (
	"fmt"
	"sort"
	"strings"
)

// lrSymKind distinguishes LR transition symbols. Named and inline
// multiterminals share a transition when their ordered member lists match.
type lrSymKind int

const (
	lrSymNT lrSymKind = iota
	lrSymTok
	lrSymMulti
)

type lrRule struct {
	id        int
	lhs       string // "$accept" for rule 0
	lhsNT     int    // -1 for "$accept"
	altIdx    int    // index within production, -1 for rule 0
	rhs       []int  // lrSymIDs
	rhsPos    []Pos  // source pos of each RHS symbol
	lhsPos    Pos
	precLevel int
	precAssoc PrecAssoc
	precSym   string
	precPos   Pos
}

type lrSym struct {
	id      int
	kind    lrSymKind
	name    string
	ntID    int
	members []int // unique terminal IDs in declaration order
}

type lrActionKind int

const (
	actNone lrActionKind = iota
	actShift
	actReduce
	actAccept
	actError // explicit %nonassoc resolution (blocks %fallback)
)

type lrAction struct {
	kind      lrActionKind
	nextState int
	ruleID    int
}

func (a lrAction) equal(b lrAction) bool {
	return a.kind == b.kind && a.nextState == b.nextState && a.ruleID == b.ruleID
}

type lrItem struct {
	rule int
	dot  int
}

type lrModel struct {
	root          string
	terms         []string
	termIndex     map[string]int
	termEOF       int
	lemonOrder    []int // lookahead IDs in Lemon Symbolcmpp order ($eof first)
	termPrecLevel []int
	termPrecAssoc []PrecAssoc
	fallbackNext  []int // termID -> target termID or -1

	nts     []string
	ntIndex map[string]int

	syms     []lrSym
	symIndex map[string]int

	rules     []lrRule
	ruleIndex map[string][]int // lhs -> ruleIDs

	states      [][]lrItem
	transitions []map[int]int // state -> lrSymID -> nextState

	la [][][]bool // la[state][ruleID][termID] (length numTerms+1, where termEOF == numTerms)

	resolved      [][]lrAction       // [state][t] after Lemon S/R + R/R conflict resolution
	defaultReduce []int              // state -> most frequent ruleID or -1
	autoReduce    []bool             // state carries a pending shift-reduce action
	explicitTable []map[int]lrAction // state -> explicit non-default actions
	effective     [][]lrAction       // [state][t] after %fallback resolution

	nullable []bool
	firstNT  [][]bool // [nt][termID]

	// Recursive item helpers can participate in shared callers across selected
	// roots. Recheck entry guards against their original LR call positions.
	hasRecursivePrefixItems bool

	// Guards on original item alternatives whose shared terminal shift is proved.
	prefixItemEndGuards map[int][]string

	// reductionGotos[state][ruleID] holds possible states after the reduction.
	reductionGotos [][]map[int]bool

	// fallbackShiftReachable[terminal][state] includes shifts reachable through
	// effective reductions on the same input token, without consuming it.
	fallbackShiftReachable [][]bool
}

type precLookup struct {
	level map[string]int
	assoc map[string]PrecAssoc
}

func buildPrecLookup(g *Grammar) precLookup {
	pl := precLookup{
		level: make(map[string]int),
		assoc: make(map[string]PrecAssoc),
	}
	for _, tier := range g.Precedence {
		for _, sym := range tier.Symbols {
			pl.level[sym] = tier.Level
			pl.assoc[sym] = tier.Assoc
		}
	}
	return pl
}

func (pl precLookup) tokenPrec(name string) (int, PrecAssoc, bool) {
	lvl, ok := pl.level[name]
	if !ok || lvl == 0 {
		return 0, "", false
	}
	return lvl, pl.assoc[name], true
}

// lemonRulePrec implements Lemon's FindRulePrecedences:
// if alt.Prec is explicit ([TOKEN]), return TOKEN's precedence; otherwise scan
// RHS symbols left-to-right (expanding %token_class and A|B members in
// declaration order) and return the first terminal with declared precedence.
func lemonRulePrec(g *Grammar, pl precLookup, alt Alternative) (int, PrecAssoc, string, Pos) {
	if alt.Prec != "" {
		if lvl, assoc, ok := pl.tokenPrec(alt.Prec); ok {
			return lvl, assoc, alt.Prec, alt.PrecPos
		}
		return 0, "", "", Pos{}
	}
	for _, sym := range alt.Symbols {
		if len(sym.Members) > 0 {
			for _, m := range sym.Members {
				if lvl, assoc, ok := pl.tokenPrec(m); ok {
					return lvl, assoc, m, sym.Pos
				}
			}
			continue
		}
		if g.ByName[sym.Name] != nil {
			continue
		}
		if tc := g.ClassByName[sym.Name]; tc != nil {
			for _, m := range tc.Members {
				if lvl, assoc, ok := pl.tokenPrec(m); ok {
					return lvl, assoc, m, sym.Pos
				}
			}
			continue
		}
		if lvl, assoc, ok := pl.tokenPrec(sym.Name); ok {
			return lvl, assoc, sym.Name, sym.Pos
		}
	}
	return 0, "", "", Pos{}
}

// lemonShiftsOverRulePrec reports whether terminal sym has declared shift
// precedence greater than (or right-associative equal to) (ruleLvl, ruleAssoc).
func lemonShiftsOverRulePrec(pl precLookup, sym string, ruleLvl int, ruleAssoc PrecAssoc) (resolves bool, shifts bool) {
	sLvl, _, ok := pl.tokenPrec(sym)
	if !ok || ruleLvl == 0 {
		return false, false
	}
	if sLvl > ruleLvl {
		return true, true
	}
	if sLvl < ruleLvl {
		return true, false
	}
	switch ruleAssoc {
	case PrecRight:
		return true, true
	case PrecLeft:
		return true, false
	default:
		return true, false
	}
}

// checkActiveErrorSymbol rejects any production alternative referencing Lemon's
// built-in `error` recovery symbol with a source-located error.
func checkActiveErrorSymbol(g *Grammar) error {
	for _, p := range g.Productions {
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) == 0 && sym.Name == "error" {
					return newSourceError(sym.Pos, "built-in error recovery symbol is not supported")
				}
			}
		}
	}
	return nil
}

// buildLRModel constructs the exact LALR(1) automaton and Lemon action/fallback
// table for root, failing closed with a SourceError on any SSCONFLICT,
// unresolved shift/reduce conflict, or unresolved reduce/reduce conflict.
func buildLRModel(g *Grammar, root string) (*lrModel, error) {
	if g.ByName[root] == nil {
		return nil, fmt.Errorf("unknown root nonterminal %q", root)
	}

	pl := buildPrecLookup(g)

	// Collect closure reachable from root to keep automaton minimal and deterministic.
	closureProds, inClosure := computeClosureOrdered(g, []string{root})
	for _, p := range closureProds {
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) == 0 && sym.Name == "error" {
					return nil, newSourceError(sym.Pos, "built-in error recovery symbol is not supported in rule %s", p.Name)
				}
			}
		}
	}

	m := &lrModel{
		root:      root,
		termIndex: make(map[string]int),
		ntIndex:   make(map[string]int),
		symIndex:  make(map[string]int),
		ruleIndex: make(map[string][]int),
	}

	termSet := make(map[string]bool)
	addTerm := func(name string) {
		if name == "" || name == "error" || inClosure[name] || g.ClassByName[name] != nil {
			return
		}
		termSet[name] = true
	}
	for _, td := range g.Tokens {
		addTerm(td.Name)
	}
	for _, tc := range g.TokenClasses {
		for _, mem := range tc.Members {
			addTerm(mem)
		}
	}
	for _, fb := range g.Fallbacks {
		addTerm(fb.Target)
		for _, s := range fb.Sources {
			addTerm(s)
		}
	}
	for _, p := range closureProds {
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) > 0 {
					for _, mem := range sym.Members {
						addTerm(mem)
					}
					continue
				}
				if !inClosure[sym.Name] && g.ClassByName[sym.Name] == nil {
					addTerm(sym.Name)
				}
			}
		}
	}
	for t := range termSet {
		m.terms = append(m.terms, t)
	}
	sort.Strings(m.terms)
	for i, t := range m.terms {
		m.termIndex[t] = i
	}
	m.termEOF = len(m.terms)

	// Build Lemon Symbolcmpp lookahead order: '$' (termEOF) first, then uppercase
	// terminals in source symbol-creation order, then lowercase/underscore terminals.
	symOrder := make(map[string]int, len(g.SymOrder)+len(g.Tokens))
	for k, v := range g.SymOrder {
		symOrder[k] = v
	}
	for _, td := range g.Tokens {
		if _, ok := symOrder[td.Name]; !ok {
			symOrder[td.Name] = len(symOrder) + 1
		}
	}
	termIDsOrdered := make([]int, len(m.terms))
	for i := range m.terms {
		termIDsOrdered[i] = i
	}
	sort.Slice(termIDsOrdered, func(i, j int) bool {
		ni := m.terms[termIDsOrdered[i]]
		nj := m.terms[termIDsOrdered[j]]
		li := len(ni) > 0 && ni[0] > 'Z'
		lj := len(nj) > 0 && nj[0] > 'Z'
		if li != lj {
			return !li
		}
		oi, oki := symOrder[ni]
		oj, okj := symOrder[nj]
		if oki != okj {
			return oki
		}
		if oi != oj {
			return oi < oj
		}
		return ni < nj
	})
	m.lemonOrder = make([]int, 0, len(m.terms)+1)
	m.lemonOrder = append(m.lemonOrder, m.termEOF)
	m.lemonOrder = append(m.lemonOrder, termIDsOrdered...)

	m.termPrecLevel = make([]int, len(m.terms)+1)
	m.termPrecAssoc = make([]PrecAssoc, len(m.terms)+1)
	for i, t := range m.terms {
		if lvl, assoc, ok := pl.tokenPrec(t); ok {
			m.termPrecLevel[i] = lvl
			m.termPrecAssoc[i] = assoc
		}
	}

	m.fallbackNext = make([]int, len(m.terms)+1)
	for i := range m.fallbackNext {
		m.fallbackNext[i] = -1
	}
	for i, t := range m.terms {
		if dst, ok := g.FallbackMap[t]; ok {
			if di, ok2 := m.termIndex[dst]; ok2 {
				m.fallbackNext[i] = di
			}
		}
	}

	for i, p := range closureProds {
		m.nts = append(m.nts, p.Name)
		m.ntIndex[p.Name] = i
	}

	internSym := func(kind lrSymKind, key, name string, ntID int, members []int) int {
		if id, ok := m.symIndex[key]; ok {
			return id
		}
		id := len(m.syms)
		m.syms = append(m.syms, lrSym{
			id:      id,
			kind:    kind,
			name:    name,
			ntID:    ntID,
			members: members,
		})
		m.symIndex[key] = id
		return id
	}

	// Rule 0: $accept -> root
	rootSymID := internSym(lrSymNT, "nt:"+root, root, m.ntIndex[root], nil)
	m.rules = append(m.rules, lrRule{
		id:     0,
		lhs:    "$accept",
		lhsNT:  -1,
		altIdx: -1,
		rhs:    []int{rootSymID},
		rhsPos: []Pos{{}},
	})

	for _, p := range closureProds {
		ntID := m.ntIndex[p.Name]
		for altIdx, alt := range p.Alternatives {
			rhsIDs := make([]int, 0, len(alt.Symbols))
			rhsPos := make([]Pos, 0, len(alt.Symbols))
			for _, sym := range alt.Symbols {
				if members := multiterminalMembers(g, sym); len(members) > 0 {
					name := strings.Join(members, "|")
					seenMem := map[int]bool{}
					var memIDs []int
					for _, mem := range members {
						ti := m.termIndex[mem]
						if !seenMem[ti] {
							seenMem[ti] = true
							memIDs = append(memIDs, ti)
						}
					}
					id := internSym(lrSymMulti, "multi:"+name, name, -1, memIDs)
					rhsIDs = append(rhsIDs, id)
					rhsPos = append(rhsPos, sym.Pos)
					continue
				}
				if targetNT, isNT := m.ntIndex[sym.Name]; isNT {
					id := internSym(lrSymNT, "nt:"+sym.Name, sym.Name, targetNT, nil)
					rhsIDs = append(rhsIDs, id)
					rhsPos = append(rhsPos, sym.Pos)
					continue
				}
				ti := m.termIndex[sym.Name]
				id := internSym(lrSymTok, "tok:"+sym.Name, sym.Name, -1, []int{ti})
				rhsIDs = append(rhsIDs, id)
				rhsPos = append(rhsPos, sym.Pos)
			}
			rLvl, rAssoc, rSym, rPos := lemonRulePrec(g, pl, alt)
			ruleID := len(m.rules)
			m.rules = append(m.rules, lrRule{
				id:        ruleID,
				lhs:       p.Name,
				lhsNT:     ntID,
				altIdx:    altIdx,
				rhs:       rhsIDs,
				rhsPos:    rhsPos,
				lhsPos:    Pos{File: g.Filename, Line: alt.Line, Col: alt.Col},
				precLevel: rLvl,
				precAssoc: rAssoc,
				precSym:   rSym,
				precPos:   rPos,
			})
			m.ruleIndex[p.Name] = append(m.ruleIndex[p.Name], ruleID)
		}
	}

	m.computeNullableAndFirst()
	m.buildLR0States()
	m.computeLALR1Lookaheads()
	if err := m.resolveAndCompressActions(g.Filename); err != nil {
		return nil, err
	}
	m.computeFallbackShiftReachability()
	return m, nil
}

func (m *lrModel) computeNullableAndFirst() {
	numNT := len(m.nts)
	numT := len(m.terms)
	m.nullable = make([]bool, numNT)
	changed := true
	for changed {
		changed = false
		for _, r := range m.rules[1:] {
			if m.nullable[r.lhsNT] {
				continue
			}
			allNull := true
			for _, sid := range r.rhs {
				s := m.syms[sid]
				if s.kind != lrSymNT || !m.nullable[s.ntID] {
					allNull = false
					break
				}
			}
			if allNull {
				m.nullable[r.lhsNT] = true
				changed = true
			}
		}
	}

	m.firstNT = make([][]bool, numNT)
	for i := range m.firstNT {
		m.firstNT[i] = make([]bool, numT)
	}
	changed = true
	for changed {
		changed = false
		for _, r := range m.rules[1:] {
			dst := m.firstNT[r.lhsNT]
			for _, sid := range r.rhs {
				s := m.syms[sid]
				if s.kind != lrSymNT {
					for _, ti := range s.members {
						if !dst[ti] {
							dst[ti] = true
							changed = true
						}
					}
					break
				}
				src := m.firstNT[s.ntID]
				for ti := 0; ti < numT; ti++ {
					if src[ti] && !dst[ti] {
						dst[ti] = true
						changed = true
					}
				}
				if !m.nullable[s.ntID] {
					break
				}
			}
		}
	}
}

func (m *lrModel) closure(seed []lrItem) []lrItem {
	inSet := make(map[lrItem]bool, len(seed)*2)
	queue := make([]lrItem, 0, len(seed)*2)
	for _, it := range seed {
		if !inSet[it] {
			inSet[it] = true
			queue = append(queue, it)
		}
	}
	for head := 0; head < len(queue); head++ {
		it := queue[head]
		r := m.rules[it.rule]
		if it.dot >= len(r.rhs) {
			continue
		}
		sym := m.syms[r.rhs[it.dot]]
		if sym.kind != lrSymNT {
			continue
		}
		for _, subRule := range m.ruleIndex[sym.name] {
			sub := lrItem{rule: subRule, dot: 0}
			if !inSet[sub] {
				inSet[sub] = true
				queue = append(queue, sub)
			}
		}
	}
	sort.Slice(queue, func(i, j int) bool {
		if queue[i].rule != queue[j].rule {
			return queue[i].rule < queue[j].rule
		}
		return queue[i].dot < queue[j].dot
	})
	return queue
}

func itemSetKey(items []lrItem) string {
	var b strings.Builder
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%d", it.rule, it.dot)
	}
	return b.String()
}

func (m *lrModel) buildLR0States() {
	stateByKey := make(map[string]int)
	addState := func(items []lrItem) (int, bool) {
		k := itemSetKey(items)
		if id, ok := stateByKey[k]; ok {
			return id, false
		}
		id := len(m.states)
		m.states = append(m.states, items)
		m.transitions = append(m.transitions, make(map[int]int))
		stateByKey[k] = id
		return id, true
	}

	s0 := m.closure([]lrItem{{rule: 0, dot: 0}})
	addState(s0)

	for sid := 0; sid < len(m.states); sid++ {
		items := m.states[sid]
		bySym := make(map[int][]lrItem)
		var symOrder []int
		for _, it := range items {
			r := m.rules[it.rule]
			if it.dot >= len(r.rhs) {
				continue
			}
			symID := r.rhs[it.dot]
			if _, ok := bySym[symID]; !ok {
				symOrder = append(symOrder, symID)
			}
			bySym[symID] = append(bySym[symID], lrItem{rule: it.rule, dot: it.dot + 1})
		}
		sort.Ints(symOrder)
		for _, symID := range symOrder {
			nextItems := m.closure(bySym[symID])
			nextID, _ := addState(nextItems)
			m.transitions[sid][symID] = nextID
		}
	}
}

func (m *lrModel) gotoPath(startState int, rhs []int) (int, bool) {
	st := startState
	for _, symID := range rhs {
		nxt, ok := m.transitions[st][symID]
		if !ok {
			return -1, false
		}
		st = nxt
	}
	return st, true
}

// computeLALR1Lookaheads runs DeRemer-Pennello (1982) with Tarjan SCC fixed points
// over DR, reads, includes, and lookback to populate exact LALR(1) lookahead sets.
func (m *lrModel) computeLALR1Lookaheads() {
	type ntEdge struct {
		state int
		ntID  int
	}
	var edges []ntEdge
	edgeIdx := make(map[ntEdge]int)
	for st := range m.states {
		for symID := range m.transitions[st] {
			sym := m.syms[symID]
			if sym.kind == lrSymNT {
				e := ntEdge{state: st, ntID: sym.ntID}
				edgeIdx[e] = len(edges)
				edges = append(edges, e)
			}
		}
	}

	width := len(m.terms) + 1 // extra bit is m.termEOF
	follow := make([][]bool, len(edges))
	for i := range follow {
		follow[i] = make([]bool, width)
	}

	// DR(p, A): terminals shifted out of q = goto(p, A), plus $eof on (0, root).
	for i, e := range edges {
		symID := m.symIndex["nt:"+m.nts[e.ntID]]
		q := m.transitions[e.state][symID]
		for qSymID := range m.transitions[q] {
			qs := m.syms[qSymID]
			if qs.kind != lrSymNT {
				for _, ti := range qs.members {
					follow[i][ti] = true
				}
			}
		}
		if e.state == 0 && m.nts[e.ntID] == m.root {
			follow[i][m.termEOF] = true
		}
	}

	// Build `reads` relation and resolve Read(p, A).
	readsAdj := make([][]int, len(edges))
	for i, e := range edges {
		symID := m.symIndex["nt:"+m.nts[e.ntID]]
		q := m.transitions[e.state][symID]
		for qSymID := range m.transitions[q] {
			qs := m.syms[qSymID]
			if qs.kind == lrSymNT && m.nullable[qs.ntID] {
				if j, ok := edgeIdx[ntEdge{state: q, ntID: qs.ntID}]; ok && j != i {
					readsAdj[i] = append(readsAdj[i], j)
				}
			}
		}
	}
	propagateSCC(readsAdj, follow)

	// Build `includes` and `lookback`.
	// For each nonterminal transition (p, A): for each rule B -> beta A gamma,
	// where gamma =>* epsilon, for every state p' where gotoPath(p', beta) == p:
	// Follow(p, A) includes Follow(p', B).
	// Also, for every rule B -> omega and state p' where gotoPath(p', omega) == q:
	// LA(q, B -> omega) includes Follow(p', B).
	includesAdj := make([][]int, len(edges))
	m.reductionGotos = make([][]map[int]bool, len(m.states))
	lookback := make(map[int][]int) // state*numRules + ruleID -> []edgeID
	numRules := len(m.rules)
	for st := range m.states {
		m.reductionGotos[st] = make([]map[int]bool, numRules)
	}

	for st := range m.states {
		for _, it := range m.states[st] {
			if it.dot != 0 {
				continue
			}
			r := m.rules[it.rule]
			if r.lhsNT < 0 {
				continue // rule 0 ($accept -> root) is handled explicitly on $eof
			}
			lhsEdge, hasLHSEdge := edgeIdx[ntEdge{state: st, ntID: r.lhsNT}]
			if !hasLHSEdge {
				continue
			}
			cur := st
			for k, sid := range r.rhs {
				sym := m.syms[sid]
				if sym.kind == lrSymNT {
					// Check if suffix r.rhs[k+1:] can derive epsilon.
					suffixNull := true
					for j := k + 1; j < len(r.rhs); j++ {
						ns := m.syms[r.rhs[j]]
						if ns.kind != lrSymNT || !m.nullable[ns.ntID] {
							suffixNull = false
							break
						}
					}
					if suffixNull {
						if innerEdge, ok := edgeIdx[ntEdge{state: cur, ntID: sym.ntID}]; ok && innerEdge != lhsEdge {
							includesAdj[innerEdge] = append(includesAdj[innerEdge], lhsEdge)
						}
					}
				}
				nxt, ok := m.transitions[cur][sid]
				if !ok {
					cur = -1
					break
				}
				cur = nxt
			}
			if cur >= 0 {
				key := cur*numRules + r.id
				lookback[key] = append(lookback[key], lhsEdge)
				if m.reductionGotos[cur][r.id] == nil {
					m.reductionGotos[cur][r.id] = make(map[int]bool)
				}
				after := m.transitions[st][m.symIndex["nt:"+r.lhs]]
				m.reductionGotos[cur][r.id][after] = true
			}
		}
	}
	propagateSCC(includesAdj, follow)

	m.la = make([][][]bool, len(m.states))
	for st := range m.states {
		m.la[st] = make([][]bool, numRules)
		for _, it := range m.states[st] {
			r := m.rules[it.rule]
			if it.dot < len(r.rhs) {
				continue
			}
			vec := make([]bool, width)
			if r.id == 0 {
				vec[m.termEOF] = true
			} else {
				for _, eID := range lookback[st*numRules+r.id] {
					src := follow[eID]
					for t := 0; t < width; t++ {
						if src[t] {
							vec[t] = true
						}
					}
				}
			}
			m.la[st][r.id] = vec
		}
	}
}

// propagateSCC computes least fixed point vec[u] |= vec[v] for all u -> v
// over adj using Tarjan's strongly connected components algorithm.
func propagateSCC(adj [][]int, vec [][]bool) {
	n := len(adj)
	if n == 0 {
		return
	}
	index := 0
	indices := make([]int, n)
	lowlink := make([]int, n)
	onStack := make([]bool, n)
	for i := range indices {
		indices[i] = -1
	}
	var stack []int
	var strong func(v int)
	strong = func(v int) {
		indices[v] = index
		lowlink[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == -1 {
				strong(w)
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
			var scc []int
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			// Because dependencies are already resolved for successors outside this
			// SCC before SCC root finishes (reverse topological order!), merge all
			// SCC members + out-edges cleanly into SCC[0], then broadcast to all members.
			base := scc[0]
			for _, member := range scc {
				if member != base {
					orBoolVec(vec[base], vec[member])
				}
				for _, w := range adj[member] {
					orBoolVec(vec[base], vec[w])
				}
			}
			for _, member := range scc[1:] {
				orBoolVec(vec[member], vec[base])
			}
		}
	}
	for v := 0; v < n; v++ {
		if indices[v] == -1 {
			strong(v)
		}
	}
}

func orBoolVec(dst, src []bool) {
	for i, b := range src {
		if b {
			dst[i] = true
		}
	}
}

func (m *lrModel) termName(t int) string {
	if t == m.termEOF {
		return "$eof"
	}
	if t >= 0 && t < len(m.terms) {
		return m.terms[t]
	}
	return fmt.Sprintf("<term#%d>", t)
}

func (m *lrModel) symbolPosInState(st int, symID int) Pos {
	for _, it := range m.states[st] {
		r := m.rules[it.rule]
		if it.dot < len(r.rhs) && r.rhs[it.dot] == symID {
			if p := r.rhsPos[it.dot]; p.Line > 0 {
				return p
			}
			return r.lhsPos
		}
	}
	return Pos{}
}

func (m *lrModel) resolveAndCompressActions(defaultFile string) error {
	numStates := len(m.states)
	width := len(m.terms) + 1
	m.resolved = make([][]lrAction, numStates)
	m.defaultReduce = make([]int, numStates)
	m.autoReduce = make([]bool, numStates)
	m.explicitTable = make([]map[int]lrAction, numStates)
	m.effective = make([][]lrAction, numStates)

	for st := range m.states {
		m.resolved[st] = make([]lrAction, width)
		m.effective[st] = make([]lrAction, width)
		m.explicitTable[st] = make(map[int]lrAction)
		m.defaultReduce[st] = -1

		// 1. Collect shift actions grouped by target terminal and check SSCONFLICT
		// whenever two distinct LR shift symbols in state st share a member terminal.
		type shiftEntry struct {
			symID     int
			nextState int
			pos       Pos
		}
		shiftByTerm := make(map[int]shiftEntry)
		var transSyms []int
		for symID := range m.transitions[st] {
			if m.syms[symID].kind != lrSymNT {
				transSyms = append(transSyms, symID)
			}
		}
		sort.Ints(transSyms)
		for _, symID := range transSyms {
			sym := m.syms[symID]
			nextSt := m.transitions[st][symID]
			pos := m.symbolPosInState(st, symID)
			for _, t := range sym.members {
				if prev, exists := shiftByTerm[t]; exists && prev.symID != symID {
					if pos.Line == 0 {
						pos = prev.pos
					}
					if pos.File == "" {
						pos.File = defaultFile
					}
					return newSourceError(
						pos,
						"unresolved Lemon shift/shift conflict on terminal %s between %s and %s",
						m.termName(t), m.syms[prev.symID].name, sym.name,
					)
				}
				shiftByTerm[t] = shiftEntry{symID: symID, nextState: nextSt, pos: pos}
			}
		}

		// 2. Lemon Action_sort compares reductions by original rule order.
		// LR IDs group alternatives by LHS, so compare their source positions.
		var reduceRules []int
		for _, it := range m.states[st] {
			r := m.rules[it.rule]
			if it.dot >= len(r.rhs) {
				reduceRules = append(reduceRules, r.id)
			}
		}
		sort.Slice(reduceRules, func(i, j int) bool {
			a, b := reduceRules[i], reduceRules[j]
			if a == 0 || b == 0 {
				return a < b // Keep the synthetic accept rule first.
			}
			left, right := m.rules[a].lhsPos, m.rules[b].lhsPos
			leftInSource := left.Line > 0 && left.Col > 0
			rightInSource := right.Line > 0 && right.Col > 0
			if leftInSource != rightInSource {
				return leftInSource // Augmentation rules have no grammar column.
			}
			if leftInSource {
				if left.Line != right.Line {
					return left.Line < right.Line
				}
				if left.Col != right.Col {
					return left.Col < right.Col
				}
			}
			return a < b
		})

		// 3. Resolve conflicts per lookahead terminal t in [0..termEOF].
		for t := 0; t < width; t++ {
			sh, hasShift := shiftByTerm[t]
			var reds []int
			for _, rid := range reduceRules {
				if vec := m.la[st][rid]; vec != nil && vec[t] {
					reds = append(reds, rid)
				}
			}

			if !hasShift && len(reds) == 0 {
				continue
			}
			var cur lrAction
			hasCur := false
			curRuleIdx := -1

			if hasShift {
				cur = lrAction{kind: actShift, nextState: sh.nextState}
				hasCur = true
			}

			for _, rid := range reds {
				if rid == 0 {
					// Rule 0 ($accept -> root) on $eof -> ACCEPT.
					if !hasCur {
						cur = lrAction{kind: actAccept}
						hasCur = true
						continue
					}
					r := m.rules[curRuleIdx]
					return newSourceError(r.lhsPos, "unresolved conflict with accept action on $eof in rule %s", r.lhs)
				}

				candRule := m.rules[rid]
				if !hasCur {
					cur = lrAction{kind: actReduce, ruleID: rid}
					curRuleIdx = rid
					hasCur = true
					continue
				}

				switch cur.kind {
				case actShift:
					tLvl := m.termPrecLevel[t]
					tAssoc := m.termPrecAssoc[t]
					if tLvl == 0 || candRule.precLevel == 0 {
						errPos := candRule.lhsPos
						if candRule.precLevel != 0 && sh.pos.Line > 0 {
							errPos = sh.pos
						}
						if errPos.File == "" {
							errPos.File = defaultFile
						}
						return newSourceError(
							errPos,
							"unresolved Lemon shift/reduce conflict on %s shifting %s vs reducing rule %s",
							m.termName(t), m.syms[sh.symID].name, candRule.lhs,
						)
					}
					if candRule.precLevel > tLvl {
						cur = lrAction{kind: actReduce, ruleID: rid}
						curRuleIdx = rid
					} else if candRule.precLevel == tLvl {
						switch tAssoc {
						case PrecLeft:
							cur = lrAction{kind: actReduce, ruleID: rid}
							curRuleIdx = rid
						case PrecRight:
							// SHIFT stays winner
						case PrecNonAssoc:
							// Lemon rewrites the shift to an explicit error but keeps
							// the competing reduction for default selection.
							cur = lrAction{kind: actError, ruleID: rid}
							curRuleIdx = -1
						}
					}
					// If tLvl > candRule.precLevel: SHIFT stays winner.

				case actReduce:
					winRule := m.rules[curRuleIdx]
					if winRule.precLevel == 0 || candRule.precLevel == 0 || winRule.precLevel == candRule.precLevel {
						errPos := candRule.lhsPos
						if errPos.Line == 0 {
							errPos = winRule.lhsPos
						}
						if errPos.File == "" {
							errPos.File = defaultFile
						}
						return newSourceError(
							errPos,
							"unresolved Lemon reduce/reduce conflict on %s between rules %s and %s",
							m.termName(t), winRule.lhs, candRule.lhs,
						)
					}
					if candRule.precLevel > winRule.precLevel {
						cur = lrAction{kind: actReduce, ruleID: rid}
						curRuleIdx = rid
					}

				case actError, actAccept:
					errPos := candRule.lhsPos
					if errPos.File == "" {
						errPos.File = defaultFile
					}
					return newSourceError(
						errPos,
						"unresolved Lemon conflict involving %%nonassoc error action and reduction %s on %s",
						candRule.lhs, m.termName(t),
					)
				}
			}

			m.resolved[st][t] = cur
		}

		// 4. Select default reduction (most frequent REDUCE ruleID in state st,
		// matching Lemon CompressTables by keeping the first tied reduction
		// encountered in Lemon lookahead symbol order).
		redCounts := make(map[int]int)
		for _, t := range m.lemonOrder {
			act := m.resolved[st][t]
			if act.kind == actReduce || act.kind == actError {
				redCounts[act.ruleID]++
			}
		}
		bestRule := -1
		bestCount := 0
		for _, t := range m.lemonOrder {
			act := m.resolved[st][t]
			if act.kind != actReduce && act.kind != actError {
				continue
			}
			cnt := redCounts[act.ruleID]
			if cnt > bestCount {
				bestRule = act.ruleID
				bestCount = cnt
			}
		}
		m.defaultReduce[st] = bestRule

		// Populate explicitTable with all non-default resolved entries
		// (SHIFT, ACCEPT, ExplicitError, and non-default REDUCEs).
		for t := 0; t < width; t++ {
			act := m.resolved[st][t]
			if act.kind == actNone {
				continue
			}
			if act.kind == actReduce && act.ruleID == bestRule {
				continue
			}
			if act.kind == actError {
				if act.ruleID != bestRule {
					return newSourceError(m.rules[act.ruleID].lhsPos, "cannot represent a non-default reduction alongside a %%nonassoc error on %s", m.termName(t))
				}
				act.ruleID = 0 // Only the explicit error survives compression.
			}
			m.explicitTable[st][t] = act
		}

		// Lemon turns transitions to an auto-reduce state into shift-reduce
		// actions. The pending reduction runs before lookahead lookup, even
		// when the state still has an explicit nonassoc error entry.
		autoReduce := bestRule >= 0 && m.rules[bestRule].lhs != m.root
		for symID := range m.transitions[st] {
			if m.syms[symID].kind == lrSymNT {
				autoReduce = false
				break
			}
		}
		for _, act := range m.explicitTable[st] {
			if act.kind == actShift || act.kind == actReduce {
				autoReduce = false
				break
			}
		}
		m.autoReduce[st] = autoReduce
		for t := 0; t < width; t++ {
			m.effective[st][t], _ = m.actionAt(st, t)
		}
	}

	return nil
}

// actionAt returns Lemon's winning action and the terminal of the explicit
// table hit, or -1 when no terminal supplied the action. A pending reduction
// precedes lookup, and any explicit hit ends the fallback search.
func (m *lrModel) actionAt(state, term int) (lrAction, int) {
	if !m.autoReduce[state] {
		for hit := term; hit >= 0; hit = m.fallbackNext[hit] {
			if action, ok := m.explicitTable[state][hit]; ok {
				return action, hit
			}
		}
	}
	if rule := m.defaultReduce[state]; rule >= 0 {
		return lrAction{kind: actReduce, ruleID: rule}, -1
	}
	return lrAction{kind: actNone}, -1
}

func (m *lrModel) describeAction(state int, action lrAction, hit int) string {
	switch action.kind {
	case actShift:
		return fmt.Sprintf("shift on %s to state %d", m.termName(hit), action.nextState)
	case actReduce:
		rule := m.rules[action.ruleID]
		pos := fmt.Sprintf("%s:%d:%d", rule.lhsPos.File, rule.lhsPos.Line, rule.lhsPos.Col)
		if m.autoReduce[state] {
			return fmt.Sprintf("pending reduction of %s at %s", rule.lhs, pos)
		}
		if hit >= 0 {
			return fmt.Sprintf("reduction of %s at %s on %s", rule.lhs, pos, m.termName(hit))
		}
		return fmt.Sprintf("default reduction of %s at %s", rule.lhs, pos)
	case actError:
		return fmt.Sprintf("explicit error on %s", m.termName(hit))
	case actAccept:
		return "accept"
	default:
		return "no action"
	}
}

// shiftedSymbol checks both the winning terminal and the item transition.
// Several rules can advance on a single symbol in a merged LR state.
func (m *lrModel) shiftedSymbol(state, term, symbol int) bool {
	cached := m.effective[state][term]
	next, ok := m.transitions[state][symbol]
	if cached.kind != actShift || !ok || next != cached.nextState {
		return false
	}
	_, hit := m.actionAt(state, term)
	return m.actionShiftsSymbol(state, cached, hit, symbol)
}

func (m *lrModel) actionShiftsSymbol(state int, action lrAction, hit, symbol int) bool {
	next, ok := m.transitions[state][symbol]
	if !ok || action.kind != actShift || next != action.nextState {
		return false
	}
	for _, member := range m.syms[symbol].members {
		if member == hit {
			return true
		}
	}
	return false
}

// computeFallbackShiftReachability walks backward from effective shifts on a
// fallback token, through effective reductions on that very same token. A
// reduction can have several goto states in the merged LR automaton. We use
// the union of their reachability only to find reductions that need guards;
// the actual action at the guarded reduction state still decides the guard.
func (m *lrModel) computeFallbackShiftReachability() {
	m.fallbackShiftReachable = make([][]bool, len(m.terms))
	for t := range m.terms {
		if m.fallbackNext[t] < 0 {
			continue
		}
		reachable := make([]bool, len(m.states))
		predecessors := make([][]int, len(m.states))
		var queue []int
		for st := range m.states {
			act := m.effective[st][t]
			switch act.kind {
			case actShift:
				reachable[st] = true
				queue = append(queue, st)
			case actReduce:
				for after := range m.reductionGotos[st][act.ruleID] {
					predecessors[after] = append(predecessors[after], st)
				}
			}
		}
		for i := 0; i < len(queue); i++ {
			for _, pred := range predecessors[queue[i]] {
				if !reachable[pred] {
					reachable[pred] = true
					queue = append(queue, pred)
				}
			}
		}
		m.fallbackShiftReachable[t] = reachable
	}
}

// reductionExpected reports whether the lookahead appears in the rule's LALR
// lookahead set or can reach a caller shift. The latter includes fallback
// shifts that only become available after more reductions.
func (m *lrModel) reductionExpected(st, rid, t int) bool {
	if vec := m.la[st][rid]; vec != nil && vec[t] {
		return true
	}
	if t == m.termEOF {
		return false
	}
	reachable := m.fallbackShiftReachable[t]
	for after := range m.reductionGotos[st][rid] {
		if m.effective[after][t].kind == actShift || (reachable != nil && reachable[after]) {
			return true
		}
	}
	return false
}

func (m *lrModel) reductionBlocked(st int, r lrRule, t int) bool {
	act := m.effective[st][t]
	if act.equal(lrAction{kind: actReduce, ruleID: r.id}) ||
		(t == m.termEOF && act.kind == actAccept && r.lhs == m.root) {
		return false
	}
	return m.reductionExpected(st, r.id, t)
}

// computeClosureOrdered computes the deterministic reachable closure from roots
// preserving production order as declared in g.
func computeClosureOrdered(g *Grammar, roots []string) ([]*Production, map[string]bool) {
	inClosure := make(map[string]bool)
	var visit func(string)
	visit = func(name string) {
		if inClosure[name] {
			return
		}
		p := g.ByName[name]
		if p == nil {
			return
		}
		inClosure[name] = true
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) == 0 && g.ByName[sym.Name] != nil {
					visit(sym.Name)
				}
			}
		}
	}
	for _, r := range roots {
		visit(r)
	}
	out := make([]*Production, 0, len(inClosure))
	for _, p := range g.Productions {
		if inClosure[p.Name] {
			out = append(out, p)
		}
	}
	return out, inClosure
}
