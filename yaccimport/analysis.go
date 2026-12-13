package yaccimport

import (
	"fmt"
	"sort"
	"strings"
)

func resolveRoots(g *Grammar, requested []string) ([]string, error) {
	if len(requested) == 0 {
		if g.Start != "" {
			if g.ByName[g.Start] == nil {
				return nil, fmt.Errorf("%%start rule %q not found in productions", g.Start)
			}
			return []string{g.Start}, nil
		}
		return []string{g.Productions[0].Name}, nil
	}
	seen := map[string]bool{}
	roots := make([]string, 0, len(requested))
	for _, r := range requested {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if g.ByName[r] == nil {
			return nil, fmt.Errorf("unknown root production %q", r)
		}
		if !seen[r] {
			seen[r] = true
			roots = append(roots, r)
		}
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("no valid root productions specified")
	}
	return roots, nil
}

func computeClosure(g *Grammar, roots []string) ([]*Production, map[string]bool) {
	return computeClosureWithExprs(g, roots, nil)
}

func computeClosureWithExprs(g *Grammar, roots []string, exprSpecs map[string]ExprSpec) ([]*Production, map[string]bool) {
	inClosure := map[string]bool{}
	queue := append([]string(nil), roots...)
	for _, r := range roots {
		inClosure[r] = true
	}
	enqueue := func(name string) {
		if g.ByName[name] != nil && !inClosure[name] {
			inClosure[name] = true
			queue = append(queue, name)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if spec, isExpr := exprSpecs[cur]; isExpr {
			enqueue(spec.Atom)
			for _, op := range spec.Ops {
				if !op.Token.IsLiteral {
					enqueue(op.Token.Name)
				}
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						if !sym.IsLiteral {
							enqueue(sym.Name)
						}
					}
				}
			}
			continue
		}
		prod := g.ByName[cur]
		if prod == nil {
			continue
		}
		for _, alt := range prod.Alternatives {
			for _, sym := range alt.Symbols {
				if sym.IsLiteral {
					continue
				}
				enqueue(sym.Name)
			}
		}
	}
	// Preserve deterministic written production order from the source .y file.
	reachable := make([]*Production, 0, len(inClosure))
	for _, p := range g.Productions {
		if inClosure[p.Name] {
			reachable = append(reachable, p)
		}
	}
	return reachable, inClosure
}

func referencesRule(syms []Symbol, name string) bool {
	for _, s := range syms {
		if !s.IsLiteral && s.Name == name {
			return true
		}
	}
	return false
}

func computeNullable(reachable []*Production, inClosure map[string]bool) map[string]bool {
	return computeNullableWithExprs(reachable, inClosure, nil)
}

func computeNullableWithExprs(reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) map[string]bool {
	nullable := map[string]bool{}
	for changed := true; changed; {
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
					if sym.IsLiteral || !inClosure[sym.Name] || !nullable[sym.Name] {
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

func computePurelyEmptyWithExprs(reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) map[string]bool {
	pe := computePurelyEmpty(reachable, inClosure)
	for name := range exprSpecs {
		delete(pe, name)
	}
	return pe
}

func computePurelyEmpty(reachable []*Production, inClosure map[string]bool) map[string]bool {
	// A rule is non-empty if at least one alternative can consume >= 1 terminal.
	canConsume := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			if canConsume[p.Name] {
				continue
			}
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] || canConsume[sym.Name] {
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
	purelyEmpty := map[string]bool{}
	for _, p := range reachable {
		if !canConsume[p.Name] {
			purelyEmpty[p.Name] = true
		}
	}
	return purelyEmpty
}

func detectIndirectLeftRecursion(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	listRules map[string]listSpec,
	nonListDLR map[string]bool,
) [][]string {
	edges := map[string]map[string]bool{}
	addEdge := func(from, to string) {
		if edges[from] == nil {
			edges[from] = map[string]bool{}
		}
		edges[from][to] = true
	}

	addSeqLeftCorners := func(lhs string, syms []Symbol, skipSelf bool) {
		for _, sym := range syms {
			if sym.IsLiteral || !inClosure[sym.Name] {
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
		if spec, ok := listRules[p.Name]; ok {
			baseCanBeEmpty := false
			for _, ba := range spec.baseAlts {
				addSeqLeftCorners(p.Name, ba, false)
				allNull := true
				for _, sym := range ba {
					if sym.IsLiteral || !inClosure[sym.Name] || !nullable[sym.Name] {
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

	// Deterministic sorted adjacency lists.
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

	// Tarjan's strongly connected components.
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

	// For each nontrivial SCC, extract a deterministic cycle witness. When an
	// SCC has 2+ rules and also contains a nullable-prefix self-edge, report
	// both the multi-rule cycle witness and any self-edge(s) so self-edges never
	// mask indirect cycles in the same component.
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

func termKey(sym Symbol, nameMap map[string]string) string {
	if sym.IsLiteral {
		return fmt.Sprintf("%q", sym.Name)
	}
	if mapped, ok := nameMap[sym.Name]; ok {
		return mapped
	}
	return sym.Name
}

func computeFirstSets(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	nameMap map[string]string,
) map[string]map[string]bool {
	first := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		first[p.Name] = map[string]bool{}
	}
	addAll := func(dst, src map[string]bool) bool {
		changed := false
		for k := range src {
			if !dst[k] {
				dst[k] = true
				changed = true
			}
		}
		return changed
	}
	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			dst := first[p.Name]
			for _, alt := range p.Alternatives {
				for _, sym := range alt.Symbols {
					if sym.IsLiteral || !inClosure[sym.Name] {
						k := termKey(sym, nameMap)
						if !dst[k] {
							dst[k] = true
							changed = true
						}
						break
					}
					if addAll(dst, first[sym.Name]) {
						changed = true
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

func firstOfSequence(
	syms []Symbol,
	inClosure map[string]bool,
	nullable map[string]bool,
	first map[string]map[string]bool,
	nameMap map[string]string,
) map[string]bool {
	out := map[string]bool{}
	for _, sym := range syms {
		if sym.IsLiteral || !inClosure[sym.Name] {
			out[termKey(sym, nameMap)] = true
			break
		}
		for k := range first[sym.Name] {
			out[k] = true
		}
		if !nullable[sym.Name] {
			break
		}
	}
	return out
}

func computeFollowSets(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	listRules map[string]listSpec,
	first map[string]map[string]bool,
	nameMap map[string]string,
) map[string]map[string]bool {
	follow := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		follow[p.Name] = map[string]bool{}
	}

	addAll := func(dst, src map[string]bool) bool {
		changed := false
		for k := range src {
			if !dst[k] {
				dst[k] = true
				changed = true
			}
		}
		return changed
	}

	listTailFirst := make(map[string]map[string]bool, len(listRules))
	for name, spec := range listRules {
		tf := map[string]bool{}
		for _, tail := range spec.tails {
			addAll(tf, firstOfSequence(tail, inClosure, nullable, first, nameMap))
		}
		listTailFirst[name] = tf
	}

	processSeq := func(lhs string, syms []Symbol, afterFirst map[string]bool, afterCanBeEmpty bool) bool {
		changed := false
		trailer := map[string]bool{}
		addAll(trailer, afterFirst)
		trailerCanBeEmpty := afterCanBeEmpty

		for i := len(syms) - 1; i >= 0; i-- {
			sym := syms[i]
			if !sym.IsLiteral && inClosure[sym.Name] {
				if addAll(follow[sym.Name], trailer) {
					changed = true
				}
				if trailerCanBeEmpty && addAll(follow[sym.Name], follow[lhs]) {
					changed = true
				}
				if nullable[sym.Name] {
					addAll(trailer, first[sym.Name])
				} else {
					trailer = map[string]bool{}
					addAll(trailer, first[sym.Name])
					trailerCanBeEmpty = false
				}
			} else {
				trailer = map[string]bool{termKey(sym, nameMap): true}
				trailerCanBeEmpty = false
			}
		}
		return changed
	}

	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			if spec, ok := listRules[p.Name]; ok {
				tf := listTailFirst[p.Name]
				for _, ba := range spec.baseAlts {
					if processSeq(p.Name, ba, tf, true) {
						changed = true
					}
				}
				for _, ta := range spec.tails {
					if processSeq(p.Name, ta, tf, true) {
						changed = true
					}
				}
				continue
			}
			for _, alt := range p.Alternatives {
				if processSeq(p.Name, alt.Symbols, nil, true) {
					changed = true
				}
			}
		}
	}
	return follow
}

func intersectSorted(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func symbolsPrefixEqual(prefix, full []Symbol) bool {
	if len(prefix) >= len(full) {
		return false
	}
	for i := range prefix {
		if prefix[i] != full[i] {
			return false
		}
	}
	return true
}

func symbolsHasPrefix(prefix, full []Symbol) bool {
	if len(prefix) == 0 || len(prefix) > len(full) {
		return false
	}
	for i := range prefix {
		if prefix[i] != full[i] {
			return false
		}
	}
	return true
}

func computeContinuationFirst(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	listRules map[string]listSpec,
	first map[string]map[string]bool,
	nameMap map[string]string,
) map[string]map[string]bool {
	cont := make(map[string]map[string]bool, len(reachable))
	for _, p := range reachable {
		cont[p.Name] = map[string]bool{}
	}
	addAll := func(dst, src map[string]bool) bool {
		changed := false
		for k := range src {
			if !dst[k] {
				dst[k] = true
				changed = true
			}
		}
		return changed
	}
	scanSeq := func(dst map[string]bool, syms []Symbol) bool {
		changed := false
		consumed := false
		for _, sym := range syms {
			if sym.IsLiteral || !inClosure[sym.Name] {
				if consumed {
					k := termKey(sym, nameMap)
					if !dst[k] {
						dst[k] = true
						changed = true
					}
				}
				consumed = true
				continue
			}
			if purelyEmpty[sym.Name] {
				continue
			}
			if addAll(dst, cont[sym.Name]) {
				changed = true
			}
			if consumed {
				if addAll(dst, first[sym.Name]) {
					changed = true
				}
			}
			// Any non-purely-empty symbol (including a nullable one like opt: %empty | A)
			// can consume >= 1 token before subsequent symbols in the sequence.
			consumed = true
		}
		return changed
	}

	for changed := true; changed; {
		changed = false
		for _, p := range reachable {
			if purelyEmpty[p.Name] {
				continue
			}
			dst := cont[p.Name]
			if spec, ok := listRules[p.Name]; ok {
				for _, ba := range spec.baseAlts {
					if scanSeq(dst, ba) {
						changed = true
					}
				}
				for _, ta := range spec.tails {
					if scanSeq(dst, ta) {
						changed = true
					}
					if addAll(dst, firstOfSequence(ta, inClosure, nullable, first, nameMap)) {
						changed = true
					}
				}
				continue
			}
			for _, alt := range p.Alternatives {
				if scanSeq(dst, alt.Symbols) {
					changed = true
				}
			}
		}
	}
	return cont
}

func detectGreedyOverlaps(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	listRules map[string]listSpec,
	first map[string]map[string]bool,
	minNonEmpty map[string]int,
	maxToks map[string]int,
	nameMap map[string]string,
) []GreedyOverlapRef {
	follow := computeFollowSets(reachable, inClosure, nullable, listRules, first, nameMap)
	contFirst := computeContinuationFirst(reachable, inClosure, nullable, purelyEmpty, listRules, first, nameMap)

	seqMinNE := func(syms []Symbol) int {
		anySum := 0
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] {
				anySum++
				continue
			}
			if purelyEmpty[s.Name] {
				continue
			}
			if !nullable[s.Name] {
				anySum += minNonEmpty[s.Name]
			}
		}
		if anySum > 0 {
			return anySum
		}
		best := unboundedTokens
		for _, s := range syms {
			if !s.IsLiteral && inClosure[s.Name] && !purelyEmpty[s.Name] {
				if minNonEmpty[s.Name] < best {
					best = minNonEmpty[s.Name]
				}
			}
		}
		if best >= unboundedTokens {
			return 0
		}
		return best
	}

	seqMax := func(syms []Symbol) int {
		sum := 0
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] {
				sum = addTok(sum, 1)
				continue
			}
			if purelyEmpty[s.Name] {
				continue
			}
			sum = addTok(sum, maxToks[s.Name])
		}
		return sum
	}

	seqContFirst := func(syms []Symbol) map[string]bool {
		out := map[string]bool{}
		consumed := false
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] {
				if consumed {
					out[termKey(s, nameMap)] = true
				}
				consumed = true
				continue
			}
			if purelyEmpty[s.Name] {
				continue
			}
			for k := range contFirst[s.Name] {
				out[k] = true
			}
			if consumed {
				for k := range first[s.Name] {
					out[k] = true
				}
			}
			// Any non-purely-empty symbol can consume >= 1 token before what follows.
			consumed = true
		}
		return out
	}

	isUnitSym := func(s Symbol) bool {
		if s.IsLiteral || !inClosure[s.Name] {
			return true
		}
		return !nullable[s.Name] && minNonEmpty[s.Name] == 1 && maxToks[s.Name] == 1
	}
	symFirst := func(s Symbol) map[string]bool {
		if s.IsLiteral || !inClosure[s.Name] {
			return map[string]bool{termKey(s, nameMap): true}
		}
		return first[s.Name]
	}
	stripPurelyEmpty := func(syms []Symbol) []Symbol {
		out := make([]Symbol, 0, len(syms))
		for _, s := range syms {
			if !s.IsLiteral && inClosure[s.Name] && purelyEmpty[s.Name] {
				continue
			}
			out = append(out, s)
		}
		return out
	}

	seqIsNullable := func(syms []Symbol) bool {
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] || !nullable[s.Name] {
				return false
			}
		}
		return true
	}

	checkNestedChoiceOverlaps := func(alts [][]Symbol, fol map[string]bool) []string {
		if len(fol) == 0 || len(alts) < 2 {
			return nil
		}
		found := map[string]bool{}
		for i, rawA := range alts {
			a := stripPurelyEmpty(rawA)
			if len(a) == 0 || seqMinNE(a) == 0 {
				continue
			}
			for j, rawB := range alts {
				if i == j {
					continue
				}
				b := stripPurelyEmpty(rawB)
				if len(b) == 0 {
					continue
				}
				ia, ib := 0, 0
				mismatch := false
				for ia < len(a) && ib < len(b) && isUnitSym(a[ia]) && isUnitSym(b[ib]) {
					if len(intersectSorted(symFirst(a[ia]), symFirst(b[ib]))) == 0 {
						mismatch = true
						break
					}
					ia++
					ib++
				}
				if mismatch {
					continue
				}
				if ia == len(a) || seqIsNullable(a[ia:]) {
					if ib < len(b) {
						remFirst := firstOfSequence(b[ib:], inClosure, nullable, first, nameMap)
						for k := range remFirst {
							if fol[k] {
								found[k] = true
							}
						}
					}
					if ia == len(a) {
						continue
					}
				}
				if ib == len(b) {
					continue
				}
				remA := a[ia:]
				remB := b[ib:]
				fa := firstOfSequence(remA, inClosure, nullable, first, nameMap)
				fb := firstOfSequence(remB, inClosure, nullable, first, nameMap)
				if len(intersectSorted(fa, fb)) == 0 {
					continue
				}
				if seqMinNE(remA) >= seqMax(remB) {
					continue
				}
				cb := seqContFirst(remB)
				for k := range cb {
					if fol[k] {
						found[k] = true
					}
				}
			}
		}
		if len(found) == 0 {
			return nil
		}
		toks := make([]string, 0, len(found))
		for k := range found {
			toks = append(toks, k)
		}
		sort.Strings(toks)
		return toks
	}

	var overlaps []GreedyOverlapRef
	for _, p := range reachable {
		if purelyEmpty[p.Name] {
			continue
		}
		fol := follow[p.Name]
		if spec, ok := listRules[p.Name]; ok {
			tf := map[string]bool{}
			for _, tail := range spec.tails {
				for k := range firstOfSequence(tail, inClosure, nullable, first, nameMap) {
					tf[k] = true
				}
			}
			if nullable[p.Name] && len(fol) > 0 {
				if toks := intersectSorted(first[p.Name], fol); len(toks) > 0 {
					overlaps = append(overlaps, GreedyOverlapRef{
						Rule:   p.Name,
						Kind:   "optional",
						Tokens: toks,
					})
				}
			}
			if len(fol) > 0 {
				if toks := intersectSorted(tf, fol); len(toks) > 0 {
					overlaps = append(overlaps, GreedyOverlapRef{
						Rule:   p.Name,
						Kind:   "list",
						Tokens: toks,
					})
				}
			}
			baseFollow := map[string]bool{}
			for k := range tf {
				baseFollow[k] = true
			}
			for k := range fol {
				baseFollow[k] = true
			}
			choiceOverlapSet := map[string]bool{}
			for _, tok := range checkNestedChoiceOverlaps(spec.baseAlts, baseFollow) {
				choiceOverlapSet[tok] = true
			}
			for _, tok := range checkNestedChoiceOverlaps(spec.tails, baseFollow) {
				choiceOverlapSet[tok] = true
			}
			if len(choiceOverlapSet) > 0 {
				toks := make([]string, 0, len(choiceOverlapSet))
				for k := range choiceOverlapSet {
					toks = append(toks, k)
				}
				sort.Strings(toks)
				overlaps = append(overlaps, GreedyOverlapRef{
					Rule:   p.Name,
					Kind:   "choice",
					Tokens: toks,
				})
			}
			continue
		}
		if len(fol) == 0 {
			continue
		}
		if nullable[p.Name] {
			if toks := intersectSorted(first[p.Name], fol); len(toks) > 0 {
				overlaps = append(overlaps, GreedyOverlapRef{
					Rule:   p.Name,
					Kind:   "optional",
					Tokens: toks,
				})
			}
		}
		// Check non-list rules where one non-empty alternative is a strict prefix
		// of another (factored into `prefix suffix?`) and FIRST(suffix) overlaps FOLLOW(rule),
		// or where two alternatives share FIRST through nonterminals and the longer
		// alternative's continuation overlaps FOLLOW(rule) under longest choice.
		prefixOverlap := map[string]bool{}
		altSyms := make([][]Symbol, 0, len(p.Alternatives))
		for i, a := range p.Alternatives {
			altSyms = append(altSyms, a.Symbols)
			if len(a.Symbols) == 0 {
				continue
			}
			for j, b := range p.Alternatives {
				if i == j || !symbolsPrefixEqual(a.Symbols, b.Symbols) {
					continue
				}
				remFirst := firstOfSequence(b.Symbols[len(a.Symbols):], inClosure, nullable, first, nameMap)
				for k := range remFirst {
					if fol[k] {
						prefixOverlap[k] = true
					}
				}
			}
		}
		if len(prefixOverlap) > 0 {
			toks := make([]string, 0, len(prefixOverlap))
			for k := range prefixOverlap {
				toks = append(toks, k)
			}
			sort.Strings(toks)
			overlaps = append(overlaps, GreedyOverlapRef{
				Rule:   p.Name,
				Kind:   "prefix",
				Tokens: toks,
			})
		} else if toks := checkNestedChoiceOverlaps(altSyms, fol); len(toks) > 0 {
			overlaps = append(overlaps, GreedyOverlapRef{
				Rule:   p.Name,
				Kind:   "choice",
				Tokens: toks,
			})
		}
	}

	sortGreedyOverlaps(overlaps)
	return overlaps
}

func sortGreedyOverlaps(overlaps []GreedyOverlapRef) {
	sort.Slice(overlaps, func(i, j int) bool {
		if overlaps[i].Rule != overlaps[j].Rule {
			return overlaps[i].Rule < overlaps[j].Rule
		}
		return overlaps[i].Kind < overlaps[j].Kind
	})
}

const unboundedTokens = 1 << 28

func addTok(a, b int) int {
	if a >= unboundedTokens || b >= unboundedTokens {
		return unboundedTokens
	}
	return a + b
}

// computeTokenLengths computes the minimum non-empty terminal length and
// maximum terminal length (capped at unboundedTokens) for every reachable rule.
func computeTokenLengths(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	listRules map[string]listSpec,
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

	seqMin := func(syms []Symbol) (int, int) {
		anySum := 0
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] {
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
		// All symbols are nullable: shortest non-empty derivation picks the
		// smallest non-empty derivation among non-purely-empty symbols.
		bestNE := inf
		for _, s := range syms {
			if !s.IsLiteral && inClosure[s.Name] && !purelyEmpty[s.Name] {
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

	// Compute maximum terminal lengths using Bellman-Ford style bounded passes
	// to detect unbounded cyclic/list rules cleanly.
	maxTok := make(map[string]int, len(reachable))
	seqMax := func(syms []Symbol) int {
		sum := 0
		for _, s := range syms {
			if s.IsLiteral || !inClosure[s.Name] {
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
			if spec, ok := listRules[p.Name]; ok {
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
	// Any rule whose max still grows after |V|+1 passes is part of a cycle.
	for stepMax(true) {
	}
	return minNE, maxTok
}

func computeFirstSetsWithExprs(
	reachable []*Production,
	inClosure map[string]bool,
	nullable map[string]bool,
	nameMap map[string]string,
	exprSpecs map[string]ExprSpec,
) map[string]map[string]bool {
	first := computeFirstSets(reachable, inClosure, nullable, nameMap)
	if len(exprSpecs) == 0 {
		return first
	}
	for changed := true; changed; {
		changed = false
		for name, spec := range exprSpecs {
			if first[name] == nil {
				first[name] = map[string]bool{}
			}
			for tok := range first[spec.Atom] {
				if !first[name][tok] {
					first[name][tok] = true
					changed = true
				}
			}
			for _, op := range spec.Ops {
				if op.Form == "prefix" {
					tk := termKey(op.Token, nameMap)
					if !first[name][tk] {
						first[name][tk] = true
						changed = true
					}
				}
			}
		}
	}
	return first
}

func collectTerminals(reachable []*Production, inClosure map[string]bool, nameMap map[string]string) ([]string, []string) {
	return collectTerminalsWithExprs(reachable, inClosure, nameMap, nil)
}

func collectTerminalsWithExprs(reachable []*Production, inClosure map[string]bool, nameMap map[string]string, exprSpecs map[string]ExprSpec) ([]string, []string) {
	extSet := map[string]bool{}
	litSet := map[string]bool{}
	recordSym := func(sym Symbol) {
		if sym.IsLiteral {
			litSet[sym.Name] = true
		} else if !inClosure[sym.Name] {
			extSet[nameMap[sym.Name]] = true
		}
	}
	for _, p := range reachable {
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			for _, op := range spec.Ops {
				recordSym(op.Token)
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						recordSym(sym)
					}
				}
			}
			continue
		}
		for _, alt := range p.Alternatives {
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
	lits := make([]string, 0, len(litSet))
	for k := range litSet {
		lits = append(lits, k)
	}
	sort.Strings(lits)
	return exts, lits
}
