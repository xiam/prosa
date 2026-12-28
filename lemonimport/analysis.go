package lemonimport

import (
	"fmt"
	"sort"
	"strings"
)

// GreedyOverlapRef records an optional, list, or choice boundary whose FIRST
// overlaps FOLLOW where greedy choicePolicy=="first" lowering could mis-consume.
type GreedyOverlapRef struct {
	Rule   string   `json:"rule"`
	Kind   string   `json:"kind"`
	Tokens []string `json:"tokens"`
}

var prosaReserved = map[string]bool{
	"language": true,
	"version":  true,
	"import":   true,
	"as":       true,
	"class":    true,
	"pattern":  true,
	"token":    true,
	"skip":     true,
	"node":     true,
	"anyof":    true,
	"expr":     true,
	"root":     true,
}

func validProsaIdent(s string) bool {
	if s == "" || prosaReserved[s] {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
		} else {
			if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				return false
			}
		}
	}
	return true
}

func symTerminalNames(g *Grammar, s RHSSymbol) ([]string, bool) {
	if len(s.Accepted) > 0 {
		return s.Accepted, true
	}
	if members := multiterminalMembers(g, s); members != nil {
		return members, true
	}
	if s.Name == "" && len(s.GuardNot) > 0 {
		return nil, true
	}
	return nil, false
}

func multiterminalMembers(g *Grammar, sym RHSSymbol) []string {
	if len(sym.Members) > 0 {
		return sym.Members
	}
	if g != nil {
		if tc := g.ClassByName[sym.Name]; tc != nil {
			return tc.Members
		}
	}
	return nil
}

func computeClosureWithExprs(g *Grammar, roots []string, exprSpecs map[string]ExprSpec) ([]*Production, map[string]bool) {
	inClosure := make(map[string]bool)
	var visit func(string)
	visit = func(name string) {
		if inClosure[name] || g.ByName[name] == nil {
			return
		}
		inClosure[name] = true
		if spec, isExpr := exprSpecs[name]; isExpr {
			visit(spec.Atom)
			for _, op := range spec.Ops {
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						if _, isTerm := symTerminalNames(g, sym); !isTerm && g.ByName[sym.Name] != nil {
							visit(sym.Name)
						}
					}
				}
			}
			return
		}
		p := g.ByName[name]
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if _, isTerm := symTerminalNames(g, sym); !isTerm && g.ByName[sym.Name] != nil {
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

func symIsPureLookahead(s RHSSymbol) bool {
	return s.Name == "" && len(s.Members) == 0 && len(s.Accepted) == 0 && len(s.GuardNot) > 0
}

func computeNullableWithExprs(g *Grammar, reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) map[string]bool {
	nullable := make(map[string]bool, len(reachable))
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			if nullable[p.Name] {
				continue
			}
			if _, isExpr := exprSpecs[p.Name]; isExpr {
				continue
			}
			for _, alt := range p.Alternatives {
				allNull := true
				for _, sym := range alt.Symbols {
					if symIsPureLookahead(sym) {
						continue
					}
					if _, isTerm := symTerminalNames(g, sym); isTerm {
						allNull = false
						break
					}
					if !inClosure[sym.Name] || !nullable[sym.Name] {
						allNull = false
						break
					}
				}
				if allNull {
					nullable[p.Name] = true
					changed = true
					break
				}
			}
		}
	}
	return nullable
}

func computePurelyEmptyWithExprs(g *Grammar, reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) map[string]bool {
	canConsume := make(map[string]bool, len(reachable))
	for _, p := range reachable {
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			canConsume[p.Name] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			if canConsume[p.Name] {
				continue
			}
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if symIsPureLookahead(sym) {
						continue
					}
					if _, isTerm := symTerminalNames(g, sym); isTerm || !inClosure[sym.Name] || canConsume[sym.Name] {
						canConsume[p.Name] = true
						changed = true
						break
					}
				}
				if canConsume[p.Name] {
					break
				}
			}
		}
	}
	purelyEmpty := make(map[string]bool, len(reachable))
	for _, p := range reachable {
		if !canConsume[p.Name] {
			purelyEmpty[p.Name] = true
		}
	}
	return purelyEmpty
}

func sequenceIsNullable(g *Grammar, syms []RHSSymbol, nullable map[string]bool) bool {
	for _, sym := range syms {
		if symIsPureLookahead(sym) {
			continue
		}
		if _, isTerm := symTerminalNames(g, sym); isTerm || !nullable[sym.Name] {
			return false
		}
	}
	return true
}

// collectEmptyGuards finds the lookaheads for which every empty derivation
// of each lowered nonterminal is blocked. All guards in one derivation test
// the same input position, so collect their union. Different alternatives
// are choices, so only a token blocked by all of them blocks the rule.
func collectEmptyGuards(g *Grammar, reachable []*Production, nullable map[string]bool) (map[string][]string, error) {
	out := make(map[string][]string)
	visiting := make(map[string]bool)
	var collect func(*Production) ([]string, error)
	collect = func(p *Production) ([]string, error) {
		if guards, ok := out[p.Name]; ok {
			return guards, nil
		}
		if visiting[p.Name] {
			pos := Pos{File: g.Filename, Line: p.Line, Col: p.Col}
			return nil, newSourceError(pos, "cannot lower recursive nullable derivation in %s", p.Name)
		}
		visiting[p.Name] = true
		defer delete(visiting, p.Name)

		var blocked map[string]bool
		for _, alt := range p.Alternatives {
			if !sequenceIsNullable(g, alt.Symbols, nullable) {
				continue
			}
			altBlocked := make(map[string]bool)
			for _, tok := range alt.EndGuardNot {
				altBlocked[tok] = true
			}
			for _, sym := range alt.Symbols {
				for _, tok := range sym.GuardNot {
					altBlocked[tok] = true
				}
				if symIsPureLookahead(sym) {
					continue
				}
				guards, err := collect(g.ByName[sym.Name])
				if err != nil {
					return nil, err
				}
				for _, tok := range guards {
					altBlocked[tok] = true
				}
			}
			if blocked == nil {
				blocked = altBlocked
			} else {
				for tok := range blocked {
					if !altBlocked[tok] {
						delete(blocked, tok)
					}
				}
			}
			if len(blocked) == 0 {
				break
			}
		}
		guards := make([]string, 0, len(blocked))
		for tok := range blocked {
			guards = append(guards, tok)
		}
		sort.Strings(guards)
		out[p.Name] = guards
		return guards, nil
	}

	for _, p := range reachable {
		if nullable[p.Name] {
			if _, err := collect(p); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func detectIndirectLeftRecursion(
	g *Grammar,
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	listRules map[string]listSpec,
	nonListDLR map[string]bool,
	exprSpecs map[string]ExprSpec,
) [][]string {
	edges := map[string]map[string]bool{}
	addEdge := func(from, to string) {
		if edges[from] == nil {
			edges[from] = map[string]bool{}
		}
		edges[from][to] = true
	}

	addSeqLeftCorners := func(lhs string, syms []RHSSymbol, skipSelf bool) {
		for _, sym := range syms {
			if symIsPureLookahead(sym) {
				continue
			}
			if _, isTerm := symTerminalNames(g, sym); isTerm || !inClosure[sym.Name] {
				break
			}
			if !(skipSelf && sym.Name == lhs) {
				addEdge(lhs, sym.Name)
			}
			if !nullable[sym.Name] {
				break
			}
		}
	}

	for _, p := range reachable {
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		if spec, ok := listRules[p.Name]; ok {
			baseCanBeEmpty := false
			for _, ba := range spec.baseAlts {
				addSeqLeftCorners(p.Name, ba, false)
				allNull := true
				for _, sym := range ba {
					if symIsPureLookahead(sym) {
						continue
					}
					if _, isTerm := symTerminalNames(g, sym); isTerm || !inClosure[sym.Name] || !nullable[sym.Name] {
						allNull = false
						break
					}
				}
				if allNull {
					baseCanBeEmpty = true
				}
			}
			if baseCanBeEmpty {
				for _, tail := range spec.tails {
					addSeqLeftCorners(p.Name, tail, false)
				}
			}
			continue
		}
		skipSelf := nonListDLR[p.Name]
		for _, alt := range p.Alternatives {
			addSeqLeftCorners(p.Name, alt.Symbols, skipSelf)
		}
	}

	names := make([]string, 0, len(reachable))
	adj := map[string][]string{}
	for _, p := range reachable {
		names = append(names, p.Name)
		if m := edges[p.Name]; len(m) > 0 {
			nexts := make([]string, 0, len(m))
			for dst := range m {
				nexts = append(nexts, dst)
			}
			sort.Strings(nexts)
			adj[p.Name] = nexts
		}
	}
	sort.Strings(names)

	index := 0
	indices := map[string]int{}
	lowlink := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var sccs [][]string

	var strongConnect func(string)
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
			sort.Strings(comp)
			if len(comp) >= 2 || (len(comp) == 1 && edges[comp[0]][comp[0]]) {
				sccs = append(sccs, comp)
			}
		}
	}
	for _, n := range names {
		if indices[n] == 0 {
			strongConnect(n)
		}
	}

	var cycles [][]string
	for _, comp := range sccs {
		if len(comp) == 1 {
			cycles = append(cycles, []string{comp[0], comp[0]})
			continue
		}
		inComp := map[string]bool{}
		for _, n := range comp {
			inComp[n] = true
		}
		if cycle := shortestMultiRuleCycle(comp[0], adj, inComp); len(cycle) > 0 {
			cycles = append(cycles, cycle)
		}
		for _, n := range comp {
			if edges[n][n] {
				cycles = append(cycles, []string{n, n})
			}
		}
	}
	sort.Slice(cycles, func(i, j int) bool {
		return strings.Join(cycles[i], "->") < strings.Join(cycles[j], "->")
	})
	return cycles
}

func shortestMultiRuleCycle(start string, adj map[string][]string, inComp map[string]bool) []string {
	type node struct {
		name string
		path []string
	}
	queue := []node{}
	visited := map[string]bool{}
	for _, nxt := range adj[start] {
		if !inComp[nxt] || nxt == start {
			continue
		}
		visited[nxt] = true
		queue = append(queue, node{name: nxt, path: []string{start, nxt}})
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur.name] {
			if !inComp[nxt] {
				continue
			}
			if nxt == start {
				return append(append([]string(nil), cur.path...), start)
			}
			if !visited[nxt] {
				visited[nxt] = true
				p := append(append([]string(nil), cur.path...), nxt)
				queue = append(queue, node{name: nxt, path: p})
			}
		}
	}
	return nil
}

func buildNameMapWithExprs(g *Grammar, reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) (map[string]string, map[string]string) {
	allSyms := map[string]bool{}
	recordSym := func(sym RHSSymbol) {
		if mems, isTerm := symTerminalNames(g, sym); isTerm {
			for _, m := range mems {
				allSyms[m] = true
			}
		} else if sym.Name != "" {
			allSyms[sym.Name] = true
		}
		for _, gn := range sym.GuardNot {
			allSyms[gn] = true
		}
	}
	for _, p := range reachable {
		allSyms[p.Name] = true
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			allSyms[spec.Atom] = true
			for _, op := range spec.Ops {
				if op.Token != "" {
					allSyms[op.Token] = true
				}
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						recordSym(sym)
					}
				}
			}
			continue
		}
		for _, alt := range p.Alternatives {
			for _, gn := range alt.EndGuardNot {
				allSyms[gn] = true
			}
			for _, sym := range alt.Symbols {
				recordSym(sym)
			}
		}
	}

	sorted := make([]string, 0, len(allSyms))
	for name := range allSyms {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	used := map[string]bool{}
	nameMap := map[string]string{}
	var needRename []string
	for _, name := range sorted {
		if validProsaIdent(name) {
			used[name] = true
			nameMap[name] = name
		} else {
			needRename = append(needRename, name)
		}
	}
	sanitized := map[string]string{}
	for _, orig := range needRename {
		suffix := "_tok"
		if inClosure[orig] {
			suffix = "_rule"
		}
		base := sanitizeBase(orig) + suffix
		cand := base
		for idx := 2; used[cand] || prosaReserved[cand]; idx++ {
			cand = fmt.Sprintf("%s_%d", base, idx)
		}
		used[cand] = true
		nameMap[orig] = cand
		sanitized[orig] = cand
	}
	if len(sanitized) == 0 {
		sanitized = nil
	}
	return sanitized, nameMap
}

func collectTerminalsWithExprs(g *Grammar, reachable []*Production, inClosure map[string]bool, nameMap map[string]string, exprSpecs map[string]ExprSpec) []string {
	extSet := map[string]bool{}
	recordTerm := func(name string) {
		if name == "" || inClosure[name] {
			return
		}
		if m, ok := nameMap[name]; ok {
			extSet[m] = true
		} else {
			extSet[name] = true
		}
	}
	recordSym := func(sym RHSSymbol) {
		if mems, isTerm := symTerminalNames(g, sym); isTerm {
			for _, m := range mems {
				recordTerm(m)
			}
		} else if sym.Name != "" && !inClosure[sym.Name] {
			recordTerm(sym.Name)
		}
		for _, gn := range sym.GuardNot {
			recordTerm(gn)
		}
	}
	for _, p := range reachable {
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			for _, op := range spec.Ops {
				recordTerm(op.Token)
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						recordSym(sym)
					}
				}
			}
			continue
		}
		for _, alt := range p.Alternatives {
			for _, gn := range alt.EndGuardNot {
				recordTerm(gn)
			}
			for _, sym := range alt.Symbols {
				recordSym(sym)
			}
		}
	}
	exts := make([]string, 0, len(extSet))
	for k := range extSet {
		exts = append(exts, k)
	}
	sort.Strings(exts)
	return exts
}

func computeFirstSetsWithExprs(
	g *Grammar,
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	nameMap map[string]string,
	exprSpecs map[string]ExprSpec,
) map[string]map[string]bool {
	first := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		first[p.Name] = map[string]bool{}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range reachable {
			dst := first[p.Name]
			if spec, isExpr := exprSpecs[p.Name]; isExpr {
				for tok := range first[spec.Atom] {
					if !dst[tok] {
						dst[tok] = true
						changed = true
					}
				}
				for _, op := range spec.Ops {
					if op.Form == "prefix" && op.Token != "" {
						tk := mappedName(nameMap, op.Token)
						if !dst[tk] {
							dst[tk] = true
							changed = true
						}
					}
				}
				continue
			}
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if symIsPureLookahead(sym) {
						continue
					}
					if mems, isTerm := symTerminalNames(g, sym); isTerm {
						for _, m := range mems {
							tk := mappedName(nameMap, m)
							if !dst[tk] {
								dst[tk] = true
								changed = true
							}
						}
						break
					}
					if !inClosure[sym.Name] {
						tk := mappedName(nameMap, sym.Name)
						if !dst[tk] {
							dst[tk] = true
							changed = true
						}
						break
					}
					for k := range first[sym.Name] {
						if !dst[k] {
							dst[k] = true
							changed = true
						}
					}
					if !nullable[sym.Name] {
						break
					}
				}
			}
		}
	}
	return first
}

func mappedName(nameMap map[string]string, name string) string {
	if m, ok := nameMap[name]; ok {
		return m
	}
	return name
}

const unboundedTokens = 1 << 28

func addTok(a, b int) int {
	if a >= unboundedTokens || b >= unboundedTokens {
		return unboundedTokens
	}
	return a + b
}

func computeTokenLengths(
	g *Grammar,
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	listRules map[string]listSpec,
	exprSpecs map[string]ExprSpec,
) (map[string]int, map[string]int) {
	const inf = 1 << 29
	minAny := make(map[string]int, len(reachable))
	minNE := make(map[string]int, len(reachable))
	for _, p := range reachable {
		if nullable[p.Name] {
			minAny[p.Name] = 0
		} else {
			minAny[p.Name] = inf
		}
		minNE[p.Name] = inf
	}

	seqMin := func(syms []RHSSymbol) (int, int) {
		anySum := 0
		for _, s := range syms {
			if symIsPureLookahead(s) {
				continue
			}
			if _, isTerm := symTerminalNames(g, s); isTerm || !inClosure[s.Name] {
				anySum++
				continue
			}
			if purelyEmpty[s.Name] {
				continue
			}
			if minAny[s.Name] >= inf {
				return inf, inf
			}
			anySum += minAny[s.Name]
		}
		if anySum > 0 {
			return anySum, anySum
		}
		bestNE := inf
		for _, s := range syms {
			if symIsPureLookahead(s) {
				continue
			}
			if _, isTerm := symTerminalNames(g, s); !isTerm && inClosure[s.Name] && !purelyEmpty[s.Name] {
				if minNE[s.Name] < bestNE {
					bestNE = minNE[s.Name]
				}
			}
		}
		return 0, bestNE
	}

	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			if purelyEmpty[p.Name] {
				continue
			}
			bestAny := minAny[p.Name]
			bestNE := minNE[p.Name]
			if spec, ok := listRules[p.Name]; ok {
				baseEmpty := false
				for _, ba := range spec.baseAlts {
					a, ne := seqMin(ba)
					if a == 0 {
						baseEmpty = true
					}
					if a < bestAny {
						bestAny = a
					}
					if ne < bestNE {
						bestNE = ne
					}
				}
				if baseEmpty {
					for _, ta := range spec.tails {
						_, ne := seqMin(ta)
						if ne < bestNE {
							bestNE = ne
						}
					}
				}
			} else {
				for _, alt := range p.Alternatives {
					a, ne := seqMin(alt.Symbols)
					if a < bestAny {
						bestAny = a
					}
					if ne < bestNE {
						bestNE = ne
					}
				}
			}
			if bestAny != minAny[p.Name] {
				minAny[p.Name] = bestAny
				changed = true
			}
			if bestNE != minNE[p.Name] {
				minNE[p.Name] = bestNE
				changed = true
			}
		}
	}
	for _, p := range reachable {
		if minNE[p.Name] >= inf {
			minNE[p.Name] = 1
		}
	}

	maxTok := make(map[string]int, len(reachable))
	seqMax := func(syms []RHSSymbol) int {
		sum := 0
		for _, s := range syms {
			if symIsPureLookahead(s) {
				continue
			}
			if _, isTerm := symTerminalNames(g, s); isTerm || !inClosure[s.Name] {
				sum = addTok(sum, 1)
				continue
			}
			if purelyEmpty[s.Name] {
				continue
			}
			sum = addTok(sum, maxTok[s.Name])
		}
		return sum
	}
	stepMax := func(markUnbounded bool) bool {
		changed := false
		for _, p := range reachable {
			if purelyEmpty[p.Name] || maxTok[p.Name] >= unboundedTokens {
				continue
			}
			best := maxTok[p.Name]
			if _, isExpr := exprSpecs[p.Name]; isExpr {
				best = unboundedTokens
			} else if spec, ok := listRules[p.Name]; ok {
				hasNonEmptyTail := false
				for _, ta := range spec.tails {
					if seqMax(ta) > 0 {
						hasNonEmptyTail = true
						break
					}
				}
				if hasNonEmptyTail {
					best = unboundedTokens
				} else {
					for _, ba := range spec.baseAlts {
						if v := seqMax(ba); v > best {
							best = v
						}
					}
				}
			} else {
				for _, alt := range p.Alternatives {
					if v := seqMax(alt.Symbols); v > best {
						best = v
					}
				}
			}
			if best > maxTok[p.Name] {
				if markUnbounded {
					maxTok[p.Name] = unboundedTokens
				} else {
					maxTok[p.Name] = best
				}
				changed = true
			}
		}
		return changed
	}
	for pass := 0; pass <= len(reachable); pass++ {
		if !stepMax(false) {
			break
		}
	}
	for stepMax(true) {
	}
	return minNE, maxTok
}

func detectGreedyOverlaps(
	g *Grammar,
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	listRules map[string]listSpec,
	first map[string]map[string]bool,
	minNonEmpty map[string]int,
	maxToks map[string]int,
	nameMap map[string]string,
	exprSpecs map[string]ExprSpec,
) ([]GreedyOverlapRef, error) {
	firstOfSeq := func(syms []RHSSymbol) map[string]bool {
		out := map[string]bool{}
		for _, s := range syms {
			if symIsPureLookahead(s) {
				continue
			}
			if mems, isTerm := symTerminalNames(g, s); isTerm {
				for _, m := range mems {
					out[mappedName(nameMap, m)] = true
				}
				break
			}
			if !inClosure[s.Name] {
				out[mappedName(nameMap, s.Name)] = true
				break
			}
			for k := range first[s.Name] {
				out[k] = true
			}
			if !nullable[s.Name] {
				break
			}
		}
		return out
	}

	follow := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		follow[p.Name] = map[string]bool{}
	}
	changed := true
	for changed {
		changed = false
		addFollow := func(syms []RHSSymbol, parent string, repeatStarts map[string]bool) {
			for i, sym := range syms {
				if symIsPureLookahead(sym) {
					continue
				}
				if _, isTerm := symTerminalNames(g, sym); isTerm || !inClosure[sym.Name] {
					continue
				}
				dst := follow[sym.Name]
				suffixNull := true
				for j := i + 1; j < len(syms); j++ {
					ns := syms[j]
					if symIsPureLookahead(ns) {
						continue
					}
					for k := range firstOfSeq([]RHSSymbol{ns}) {
						if !dst[k] {
							dst[k] = true
							changed = true
						}
					}
					if _, isT := symTerminalNames(g, ns); isT || !inClosure[ns.Name] || !nullable[ns.Name] {
						suffixNull = false
						break
					}
				}
				if suffixNull {
					for _, tokens := range []map[string]bool{follow[parent], repeatStarts} {
						for k := range tokens {
							if !dst[k] {
								dst[k] = true
								changed = true
							}
						}
					}
				}
			}
		}
		for _, p := range reachable {
			if spec, isExpr := exprSpecs[p.Name]; isExpr {
				addFollow([]RHSSymbol{{Name: spec.Atom}}, p.Name, nil)
				for _, op := range spec.Ops {
					for _, alt := range op.TailAlts {
						addFollow(alt, p.Name, nil)
					}
				}
				continue
			}
			if spec, ok := listRules[p.Name]; ok {
				var repeatStarts map[string]bool
				separated := spec.contextualItemEntry || spec.nullablePrefix != nil
				if separated {
					// The separator can follow any item. The list itself
					// ends only at external callers' continuations.
					repeatStarts = firstOfSeq(spec.tails[0])
				}
				for _, ba := range spec.baseAlts {
					addFollow(ba, p.Name, repeatStarts)
				}
				for _, ta := range spec.tails {
					if spec.closer == "" && !separated && !spec.terminalFallback && !spec.reducingEntry {
						for k := range firstOfSeq(ta) {
							if !follow[p.Name][k] {
								follow[p.Name][k] = true
								changed = true
							}
						}
					}
					addFollow(ta, p.Name, repeatStarts)
				}
				continue
			}
			for _, alt := range p.Alternatives {
				addFollow(alt.Symbols, p.Name, nil)
			}
		}
	}

	intersect := func(a, b map[string]bool) []string {
		var out []string
		for k := range a {
			if b[k] {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}

	var reducingLists []string
	for _, p := range reachable {
		if listRules[p.Name].reducingEntry {
			reducingLists = append(reducingLists, p.Name)
		}
	}
	_, reducingListItems := computeClosureOrdered(g, reducingLists)
	reducingListCallers := findReducingListCallers(reachable, inClosure, reducingLists)

	var overlaps []GreedyOverlapRef
	for _, p := range reachable {
		if purelyEmpty[p.Name] {
			continue
		}
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		fol := follow[p.Name]
		if spec, ok := listRules[p.Name]; ok {
			checkChoices := (reducingListItems[p.Name] || reducingListCallers[p.Name]) &&
				spec.closer == "" && spec.nullablePrefix == nil
			tf := map[string]bool{}
			for _, tail := range spec.tails {
				tailFirst := firstOfSeq(tail)
				if checkChoices {
					if sequenceIsNullable(g, tail, nullable) {
						return nil, newSourceError(tail[0].Pos, "list %s entered through a reduction requires a consuming tail", p.Name)
					}
					if toks := intersect(tailFirst, tf); len(toks) > 0 {
						return nil, newSourceError(tail[0].Pos, "list %s has overlapping repeated alternatives on %v after entry reductions", p.Name, toks)
					}
				}
				for k := range tailFirst {
					tf[k] = true
				}
			}
			if checkChoices {
				bf := map[string]bool{}
				for _, base := range spec.baseAlts {
					baseFirst := firstOfSeq(base)
					if toks := intersect(baseFirst, bf); len(toks) > 0 {
						return nil, newSourceError(base[0].Pos, "list %s has overlapping base alternatives on %v after entry reductions", p.Name, toks)
					}
					if nullable[p.Name] {
						if toks := intersect(baseFirst, tf); len(toks) > 0 {
							return nil, newSourceError(base[0].Pos, "nullable list %s shares base and tail start tokens %v after entry reductions", p.Name, toks)
						}
					}
					for k := range baseFirst {
						bf[k] = true
					}
				}
			}
			if spec.reducingEntry {
				tokens := tf
				if nullable[p.Name] {
					tokens = first[p.Name]
				}
				if toks := intersect(tokens, fol); len(toks) > 0 {
					return nil, newSourceError(spec.tails[0][0].Pos, "list %s entered through a reduction shares tokens %v with its caller", p.Name, toks)
				}
			}
			if nullable[p.Name] && len(fol) > 0 {
				if toks := intersect(first[p.Name], fol); len(toks) > 0 {
					overlaps = append(overlaps, GreedyOverlapRef{Rule: p.Name, Kind: "optional", Tokens: toks})
				}
			}
			if len(fol) > 0 {
				if toks := intersect(tf, fol); len(toks) > 0 {
					overlaps = append(overlaps, GreedyOverlapRef{Rule: p.Name, Kind: "list", Tokens: toks})
				}
			}
			continue
		}
		isItem := reducingListItems[p.Name]
		if isItem || reducingListCallers[p.Name] {
			starts := make(map[string]bool)
			listPathStarts := make(map[string]bool)
			nullableListPath := false
			for _, alt := range p.Alternatives {
				altFirst := firstOfSeq(alt.Symbols)
				listPath := false
				for _, sym := range alt.Symbols {
					if len(sym.Members) == 0 && reducingListCallers[sym.Name] {
						listPath = true
						break
					}
				}
				competingStarts := listPathStarts
				if isItem || listPath {
					competingStarts = starts
				}
				if toks := intersect(altFirst, competingStarts); len(toks) > 0 {
					pos := Pos{File: g.Filename, Line: alt.Line, Col: alt.Col}
					if isItem {
						return nil, newSourceError(pos, "list item rule %s has overlapping alternatives on %v after entry reductions", p.Name, toks)
					}
					return nil, newSourceError(pos, "list caller %s has overlapping alternatives on %v after entry reductions", p.Name, toks)
				}
				for token := range altFirst {
					starts[token] = true
					if listPath {
						listPathStarts[token] = true
					}
				}
				nullableListPath = nullableListPath || (listPath && sequenceIsNullable(g, alt.Symbols, nullable))
			}
			if nullable[p.Name] {
				if nullableListPath {
					listPathStarts = starts
				}
				if toks := intersect(listPathStarts, fol); len(toks) > 0 {
					pos := Pos{File: g.Filename, Line: p.Line, Col: p.Col}
					return nil, newSourceError(pos, "nullable list caller %s shares tokens %v with its continuation", p.Name, toks)
				}
			}
		}
		if len(fol) > 0 && nullable[p.Name] {
			if toks := intersect(first[p.Name], fol); len(toks) > 0 {
				overlaps = append(overlaps, GreedyOverlapRef{Rule: p.Name, Kind: "optional", Tokens: toks})
			}
		}
	}
	sort.Slice(overlaps, func(i, j int) bool {
		if overlaps[i].Rule != overlaps[j].Rule {
			return overlaps[i].Rule < overlaps[j].Rule
		}
		return overlaps[i].Kind < overlaps[j].Kind
	})
	_ = minNonEmpty
	_ = maxToks
	return overlaps, nil
}

// findReducingListCallers marks direct and indirect callers of lists admitted
// by a reduction proof. Use lowered productions so specialized call names
// are checked at the same places that emitProsa uses them.
func findReducingListCallers(reachable []*Production, inClosure map[string]bool, lists []string) map[string]bool {
	callers := make(map[string]bool)
	if len(lists) == 0 {
		return callers
	}
	parents := make(map[string][]string)
	for _, p := range reachable {
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if len(sym.Members) == 0 && inClosure[sym.Name] {
					parents[sym.Name] = append(parents[sym.Name], p.Name)
				}
			}
		}
	}
	queue := append([]string(nil), lists...)
	for _, name := range queue {
		callers[name] = true
	}
	for index := 0; index < len(queue); index++ {
		for _, parent := range parents[queue[index]] {
			if !callers[parent] {
				callers[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	return callers
}
