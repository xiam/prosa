package lemonimport

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

type termMetrics struct {
	first  map[string]bool
	minTok int
	maxTok int
}

func formatLookaheadNot(toks []string, nameMap map[string]string) string {
	if len(toks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(toks))
	seen := map[string]bool{}
	for _, t := range toks {
		m := mappedName(nameMap, t)
		if !seen[m] {
			seen[m] = true
			parts = append(parts, m)
		}
	}
	sort.Strings(parts)
	if len(parts) == 1 {
		return "!" + parts[0]
	}
	return "!(" + strings.Join(parts, " | ") + ")"
}

func emitProsa(
	g *Grammar,
	reachable []*Production,
	roots []string,
	inClosure map[string]bool,
	listRules map[string]listSpec,
	exprSpecs map[string]ExprSpec,
	choicePolicy string,
	longestListRules map[string]bool,
	expandOptRules map[string]bool,
	nullable map[string]bool,
	purelyEmpty map[string]bool,
	emptyGuards map[string][]string,
	nameMap map[string]string,
	first map[string]map[string]bool,
	minNonEmpty map[string]int,
	maxToks map[string]int,
) (string, error) {
	rootSet := map[string]bool{}
	for _, r := range roots {
		rootSet[r] = true
	}

	usedNames := map[string]bool{}
	for _, mapped := range nameMap {
		usedNames[mapped] = true
	}
	coreName := map[string]string{}
	for _, p := range reachable {
		mapped := nameMap[p.Name]
		if rootSet[p.Name] && nullable[p.Name] && !purelyEmpty[p.Name] {
			base := mapped + "_nonempty"
			cand := base
			for idx := 2; usedNames[cand] || prosaReserved[cand]; idx++ {
				cand = fmt.Sprintf("%s_%d", base, idx)
			}
			usedNames[cand] = true
			coreName[p.Name] = cand
		} else {
			coreName[p.Name] = mapped
		}
	}

	termInfo := map[string]termMetrics{}
	for _, p := range reachable {
		if purelyEmpty[p.Name] {
			continue
		}
		cn := coreName[p.Name]
		termInfo[cn] = termMetrics{
			first:  first[p.Name],
			minTok: minNonEmpty[p.Name],
			maxTok: maxToks[p.Name],
		}
		if nullable[p.Name] {
			termInfo[cn+"?"] = termMetrics{
				first:  first[p.Name],
				minTok: 0,
				maxTok: maxToks[p.Name],
			}
		}
	}

	formatBaseSym := func(sym RHSSymbol) string {
		if mems, isTerm := symTerminalNames(g, sym); isTerm {
			if len(mems) == 0 {
				return ""
			}
			parts := make([]string, 0, len(mems))
			for _, m := range mems {
				parts = append(parts, mappedName(nameMap, m))
			}
			if len(parts) == 1 {
				return parts[0]
			}
			return "(" + strings.Join(parts, " | ") + ")"
		}
		if inClosure[sym.Name] {
			return coreName[sym.Name]
		}
		return mappedName(nameMap, sym.Name)
	}

	appendSymTerms := func(dest [][]string, sym RHSSymbol) [][]string {
		guard := formatLookaheadNot(sym.GuardNot, nameMap)
		if symIsPureLookahead(sym) {
			if guard == "" {
				return dest
			}
			out := make([][]string, len(dest))
			for i, br := range dest {
				out[i] = append(append([]string(nil), br...), guard)
			}
			return out
		}
		base := formatBaseSym(sym)
		if base == "" {
			return dest
		}
		isNullNT := false
		if _, isTerm := symTerminalNames(g, sym); !isTerm && inClosure[sym.Name] && nullable[sym.Name] {
			isNullNT = true
		}
		if isNullNT {
			if len(emptyGuards[sym.Name]) > 0 {
				eg := formatLookaheadNot(emptyGuards[sym.Name], nameMap)
				next := make([][]string, 0, len(dest)*2)
				for _, br := range dest {
					withS := append([]string(nil), br...)
					if guard != "" {
						withS = append(withS, guard)
					}
					withS = append(withS, base)
					withoutS := append([]string(nil), br...)
					if guard != "" {
						withoutS = append(withoutS, guard)
					}
					withoutS = append(withoutS, eg)
					next = append(next, withS, withoutS)
				}
				return next
			}
			if choicePolicy == "longest" && expandOptRules[sym.Name] {
				next := make([][]string, 0, len(dest)*2)
				for _, br := range dest {
					withS := append([]string(nil), br...)
					if guard != "" {
						withS = append(withS, guard)
					}
					withS = append(withS, base)
					withoutS := append([]string(nil), br...)
					next = append(next, withS, withoutS)
				}
				return next
			}
			out := make([][]string, len(dest))
			for i, br := range dest {
				nbr := append([]string(nil), br...)
				if guard != "" {
					nbr = append(nbr, guard)
				}
				nbr = append(nbr, base+"?")
				out[i] = nbr
			}
			return out
		}
		out := make([][]string, len(dest))
		for i, br := range dest {
			nbr := append([]string(nil), br...)
			if guard != "" {
				nbr = append(nbr, guard)
			}
			nbr = append(nbr, base)
			out[i] = nbr
		}
		return out
	}

	expandAltTerms := func(alt Alternative) [][]string {
		var filtered []RHSSymbol
		for _, s := range alt.Symbols {
			if !symIsPureLookahead(s) {
				if _, isTerm := symTerminalNames(g, s); !isTerm && inClosure[s.Name] && purelyEmpty[s.Name] {
					guards := append(slices.Clone(s.GuardNot), emptyGuards[s.Name]...)
					if len(guards) > 0 {
						filtered = append(filtered, RHSSymbol{GuardNot: guards})
					}
					continue
				}
			}
			filtered = append(filtered, s)
		}
		endGuard := formatLookaheadNot(alt.EndGuardNot, nameMap)

		hasRequired := false
		for _, s := range filtered {
			if symIsPureLookahead(s) {
				continue
			}
			if _, isTerm := symTerminalNames(g, s); isTerm || !inClosure[s.Name] || !nullable[s.Name] {
				hasRequired = true
				break
			}
		}
		if len(filtered) == 0 {
			return nil
		}

		var branches [][]string
		if hasRequired {
			branches = [][]string{{}}
			for _, s := range filtered {
				branches = appendSymTerms(branches, s)
			}
		} else {
			// Force the first consuming branch. Its preceding nullable
			// symbols still take their empty branch at the same position.
			var skipped []string
			for i, sym := range filtered {
				guard := formatLookaheadNot(sym.GuardNot, nameMap)
				if guard != "" {
					skipped = append(skipped, guard)
				}
				if symIsPureLookahead(sym) {
					continue
				}

				branch := append(slices.Clone(skipped), formatBaseSym(sym))
				sub := [][]string{branch}
				for _, next := range filtered[i+1:] {
					sub = appendSymTerms(sub, next)
				}
				branches = append(branches, sub...)

				if emptyGuard := formatLookaheadNot(emptyGuards[sym.Name], nameMap); emptyGuard != "" {
					skipped = append(skipped, emptyGuard)
				}
			}
		}

		if endGuard != "" {
			for i := range branches {
				if len(branches[i]) > 0 {
					branches[i] = append(branches[i], endGuard)
				}
			}
		}
		return branches
	}

	formatSeqs := func(seqs [][]string) []string {
		if choicePolicy == "longest" {
			out := make([]string, 0, len(seqs))
			for _, seq := range seqs {
				if len(seq) == 0 {
					continue
				}
				out = append(out, strings.Join(seq, " "))
			}
			return out
		}
		return factoredExprs(factorTermAltsInternal(seqs, termInfo))
	}

	var b strings.Builder
	b.WriteString("// Generated by lemon2prosa; DO NOT EDIT.\n")
	b.WriteString("// Roots: " + strings.Join(roots, ", ") + "\n")
	b.WriteString("// Compile with: prosa generate-go -choice-policy " + choicePolicy + "\n\n")

	for _, p := range reachable {
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			if purelyEmpty[spec.Atom] || nullable[spec.Atom] {
				pos := Pos{File: g.Filename, Line: p.Line, Col: p.Col}
				return "", newSourceError(pos, "cannot preserve the empty branch of expression atom %s in %s", spec.Atom, p.Name)
			}
			rendered, err := formatExprSpec(g, spec, nameMap, inClosure, coreName, purelyEmpty, nullable, emptyGuards, first, formatBaseSym)
			if err != nil {
				return "", err
			}
			b.WriteString(rendered)
			continue
		}
		if purelyEmpty[p.Name] {
			if rootSet[p.Name] {
				return "", fmt.Errorf("root production %q matches only empty input and cannot be emitted as a Prosa node", p.Name)
			}
			continue
		}

		var alts []string
		if spec, ok := listRules[p.Name]; ok {
			var baseSeqs [][]string
			baseCanBeEmpty := false
			for _, ba := range spec.baseAlts {
				if sequenceIsNullable(g, ba, nullable) {
					baseCanBeEmpty = true
				}
				baseSeqs = append(baseSeqs, expandAltTerms(Alternative{Symbols: ba})...)
			}
			var tailSeqs [][]string
			for _, ta := range spec.tails {
				tailSeqs = append(tailSeqs, expandAltTerms(Alternative{Symbols: ta})...)
			}
			baseExprs := formatSeqs(baseSeqs)
			tailExprs := formatSeqs(tailSeqs)
			emptyBasePrefix := formatLookaheadNot(emptyGuards[p.Name], nameMap)
			if emptyBasePrefix != "" {
				emptyBasePrefix += " "
			}

			if choicePolicy == "longest" && longestListRules[p.Name] && len(tailExprs) > 0 {
				tailHelper := coreName[p.Name] + "__list_tail"
				for idx := 2; usedNames[tailHelper] || prosaReserved[tailHelper]; idx++ {
					tailHelper = fmt.Sprintf("%s__list_tail_%d", coreName[p.Name], idx)
				}
				usedNames[tailHelper] = true
				tailGroup := groupForSuffix(tailExprs)
				emitNodeDecl(&b, tailHelper, []string{
					tailGroup + " " + tailHelper,
					tailGroup,
				})
				if len(baseExprs) == 0 {
					alts = []string{emptyBasePrefix + tailHelper}
				} else {
					basePart := strings.Join(baseExprs, " | ")
					if len(baseExprs) > 1 {
						basePart = "(" + basePart + ")"
					}
					alts = append(alts, basePart+" "+tailHelper, basePart)
					if baseCanBeEmpty {
						alts = append(alts, emptyBasePrefix+tailHelper)
					}
				}
			} else {
				tailGroup := groupForSuffix(tailExprs)
				switch {
				case len(tailExprs) == 0:
					alts = baseExprs
				case len(baseExprs) == 0:
					alts = []string{emptyBasePrefix + tailGroup + "+"}
				case emptyBasePrefix == "" && len(baseExprs) == 1 && len(tailExprs) == 1 && baseExprs[0] == tailExprs[0]:
					alts = []string{tailGroup + "+"}
				default:
					basePart := strings.Join(baseExprs, " | ")
					if len(baseExprs) > 1 {
						basePart = "(" + basePart + ")"
					}
					alts = append(alts, basePart+" "+tailGroup+"*")
					if baseCanBeEmpty {
						alts = append(alts, emptyBasePrefix+tailGroup+"+")
					}
				}
			}
		} else {
			var seqs [][]string
			for _, alt := range p.Alternatives {
				seqs = append(seqs, expandAltTerms(alt)...)
			}
			alts = formatSeqs(seqs)
		}

		alts = dedupeStrings(alts)
		if len(alts) == 0 {
			continue
		}
		emitNodeDecl(&b, coreName[p.Name], alts)
		if rootSet[p.Name] && nullable[p.Name] {
			emptyGuard := formatLookaheadNot(emptyGuards[p.Name], nameMap)
			if emptyGuard == "" {
				emitNodeDecl(&b, nameMap[p.Name], []string{coreName[p.Name] + "?"})
			} else {
				emitNodeDecl(&b, nameMap[p.Name], []string{coreName[p.Name], emptyGuard})
			}
		}
	}

	return b.String(), nil
}

func formatExprSpec(g *Grammar, spec ExprSpec, nameMap map[string]string, inClosure map[string]bool, coreName map[string]string, purelyEmpty, nullable map[string]bool, emptyGuards map[string][]string, first map[string]map[string]bool, formatBaseSym func(RHSSymbol) string) (string, error) {
	var b strings.Builder
	exprName := mappedName(nameMap, spec.Name)
	atomName := mappedName(nameMap, spec.Atom)
	if inClosure[spec.Atom] && coreName[spec.Atom] != "" {
		atomName = coreName[spec.Atom]
	}
	fmt.Fprintf(&b, "expr %s = {\n", exprName)
	fmt.Fprintf(&b, "  atom %s;\n", atomName)
	for _, op := range spec.Ops {
		tokStr := mappedName(nameMap, op.Token)
		switch op.Form {
		case "prefix":
			fmt.Fprintf(&b, "  prefix %d %s as %s;\n", op.Power, tokStr, op.Kind)
		case "infix":
			fmt.Fprintf(&b, "  infix %s %d %s as %s;\n", op.Assoc, op.Power, tokStr, op.Kind)
		case "postfix":
			if len(op.TailAlts) == 0 {
				fmt.Fprintf(&b, "  postfix %d %s as %s;\n", op.Power, tokStr, op.Kind)
			} else if op.sharedLead || len(op.postfixHelperTails) != 0 {
				tail, err := formatConsumingPostfixTail(g, spec.Owner, op, nameMap, nullable, purelyEmpty, emptyGuards, first, formatBaseSym)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&b, "  postfix %d %s as %s tail %s;\n", op.Power, tokStr, op.Kind, tail)
			} else {
				tailParts := make([]string, 0, len(op.TailAlts))
				for i, alt := range op.TailAlts {
					parts := make([]string, 0, len(alt))
					for _, s := range alt {
						// Tail references use the consuming core. Even an unguarded
						// empty alternative would be lost here.
						if purelyEmpty[s.Name] || nullable[s.Name] {
							return "", newSourceError(s.Pos, "cannot preserve the empty branch of production %s in postfix tail of %s", s.Name, spec.Name)
						}
						if gStr := formatLookaheadNot(s.GuardNot, nameMap); gStr != "" {
							parts = append(parts, gStr)
						}
						if symIsPureLookahead(s) {
							continue
						}
						if mems, isTerm := symTerminalNames(g, s); isTerm {
							tp := make([]string, 0, len(mems))
							for _, m := range mems {
								tp = append(tp, mappedName(nameMap, m))
							}
							if len(tp) == 1 {
								parts = append(parts, tp[0])
							} else if len(tp) > 1 {
								parts = append(parts, "("+strings.Join(tp, " | ")+")")
							}
						} else if inClosure[s.Name] {
							cn := coreName[s.Name]
							if cn == "" {
								cn = mappedName(nameMap, s.Name)
							}
							parts = append(parts, cn)
						} else {
							parts = append(parts, mappedName(nameMap, s.Name))
						}
					}
					if slices.Contains(op.aliasSuffixAlts, i) {
						// Parse the operand once before testing the marker. A
						// first-choice parser commits after seeing that operand.
						last := len(parts) - 2
						marker := parts[last]
						parts = append(parts[:last], fmt.Sprintf("(%s %s | !%s)", marker, parts[last+1], marker))
					}
					if len(parts) > 0 {
						tailParts = append(tailParts, strings.Join(parts, " "))
					}
				}
				tailExpr := strings.Join(tailParts, " | ")
				if len(tailParts) > 1 {
					tailExpr = "(" + tailExpr + ")"
				}
				fmt.Fprintf(&b, "  postfix %d %s as %s tail %s;\n", op.Power, tokStr, op.Kind, tailExpr)
			}
		}
	}
	b.WriteString("}\n")
	return b.String(), nil
}

type postfixTailPart struct {
	text  string
	first []string
	pos   Pos
}

func formatConsumingPostfixTail(g *Grammar, expr string, op ExprOpSpec, nameMap map[string]string, nullable, purelyEmpty map[string]bool, emptyGuards map[string][]string, first map[string]map[string]bool, formatBaseSym func(RHSSymbol) string) (string, error) {
	var tails [][]postfixTailPart
	for altIndex, alt := range op.TailAlts {
		var parts []postfixTailPart
		for i, sym := range alt {
			if symIsPureLookahead(sym) {
				// The nonassociative guard follows a consuming operand.
				parts[len(parts)-1].text += " " + formatLookaheadNot(sym.GuardNot, nameMap)
				continue
			}
			base := formatBaseSym(sym)
			starts := maps.Clone(first[sym.Name])
			if members, terminal := symTerminalNames(g, sym); terminal || g.ByName[sym.Name] == nil {
				if !terminal {
					members = []string{sym.Name}
				}
				starts = make(map[string]bool, len(members))
				for _, token := range members {
					starts[mappedName(nameMap, token)] = true
				}
			}
			for _, token := range sym.GuardNot {
				delete(starts, mappedName(nameMap, token))
			}

			if nullable[sym.Name] {
				// The empty payload is valid only when the next token is
				// the required delimiter. Keep the delimiter outside the
				// optional branch so both paths have to consume it.
				if i+1 >= len(alt) {
					return "", newSourceError(sym.Pos, "nullable postfix tail child %s in %s requires a following terminal", sym.Name, expr)
				}
				next := alt[i+1]
				closers, terminal := symTerminalNames(g, next)
				if !terminal && g.ByName[next.Name] == nil {
					closers = []string{next.Name}
				}
				if len(closers) == 0 {
					return "", newSourceError(sym.Pos, "nullable postfix tail child %s in %s requires a following terminal", sym.Name, expr)
				}
				for _, token := range closers {
					mapped := mappedName(nameMap, token)
					if starts[mapped] || slices.Contains(emptyGuards[sym.Name], token) || slices.Contains(sym.GuardNot, token) {
						return "", newSourceError(sym.Pos, "nullable postfix tail child %s in %s conflicts with the following terminal %s", sym.Name, expr, token)
					}
					starts[mapped] = true
				}
				empty := "&" + formatBaseSym(next)
				if purelyEmpty[sym.Name] {
					base = empty
				} else {
					base = "(" + base + " | " + empty + ")"
				}
			}
			if guard := formatLookaheadNot(sym.GuardNot, nameMap); guard != "" {
				base = guard + " " + base
			}
			if len(starts) == 0 {
				return "", newSourceError(sym.Pos, "cannot prove the entry of postfix tail symbol %s in %s", sym.Name, expr)
			}
			parts = append(parts, postfixTailPart{text: base, first: slices.Sorted(maps.Keys(starts)), pos: sym.Pos})
		}
		if slices.Contains(op.aliasSuffixAlts, altIndex) {
			tails = append(tails, parts[:len(parts)-2])
		}
		tails = append(tails, parts)
	}
	return factorOperatorTails(tails, op.Token, expr, op.sharedLead, Pos{})
}

// Factor the common prefix before choosing a tail. Each remaining
// choice is decided by the next token under either choice policy.
func factorOperatorTails(tails [][]postfixTailPart, lead, expr string, shared bool, prefixPos Pos) (string, error) {
	if len(tails) == 1 {
		parts := make([]string, 0, len(tails[0]))
		for _, part := range tails[0] {
			parts = append(parts, part.text)
		}
		return strings.Join(parts, " "), nil
	}
	type branch struct {
		head postfixTailPart
		rest [][]postfixTailPart
	}
	var branches []branch
	byHead := map[string]int{}
	byToken := map[string]postfixTailPart{}
	ends := 0
	for _, tail := range tails {
		if len(tail) == 0 {
			ends++
			continue
		}
		head := tail[0]
		index, exists := byHead[head.text]
		if !exists {
			for _, token := range head.first {
				if previous, ok := byToken[token]; ok {
					return "", newSourceError(head.pos, "operator tails after %s in %s overlap on %s with the continuation at %s", lead, expr, token, previous.pos.format(""))
				}
				byToken[token] = head
			}
			index = len(branches)
			byHead[head.text] = index
			branches = append(branches, branch{head: head})
		}
		branches[index].rest = append(branches[index].rest, tail[1:])
	}
	if ends > 1 && shared {
		return "", newSourceError(prefixPos, "indistinguishable operator tails after %s in expr %s", lead, expr)
	}
	if len(branches) == 0 {
		return "", nil
	}
	if ends > 0 && !shared {
		return "", newSourceError(branches[0].head.pos, "postfix helper tail after %s in %s has a shorter competing alternative", lead, expr)
	}
	choices := make([]string, 0, len(branches)+1)
	for _, branch := range branches {
		rest, err := factorOperatorTails(branch.rest, lead, expr, shared, branch.head.pos)
		if err != nil {
			return "", err
		}
		part := branch.head.text
		if rest != "" {
			part += " " + rest
		}
		choices = append(choices, part)
	}
	if ends > 0 {
		// A matching extension owns the next token. Guard the empty arm
		// even under longest choice, where an incomplete extension
		// would otherwise fall back to the completed shorter operator.
		choices = append(choices, formatLookaheadNot(slices.Sorted(maps.Keys(byToken)), nil))
	}
	if len(choices) == 1 {
		return choices[0], nil
	}
	return "(" + strings.Join(choices, " | ") + ")", nil
}

type factoredAlt struct {
	expr         string
	nullable     bool
	optionalHead bool
	minTok       int
	maxTok       int
	minTerms     int
	first        map[string]bool
	order        int
}

func termIsOptional(t string) bool {
	return strings.HasSuffix(t, "?") || strings.HasSuffix(t, "*")
}

func termIsLookahead(t string) bool {
	return strings.HasPrefix(t, "!") || strings.HasPrefix(t, "&")
}

func factoredExprs(res []factoredAlt) []string {
	out := make([]string, 0, len(res))
	for _, r := range res {
		out = append(out, r.expr)
	}
	return dedupeStrings(out)
}

func copyTokenSet(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k := range src {
		out[k] = true
	}
	return out
}

func factorTermAltsInternal(seqs [][]string, info map[string]termMetrics) []factoredAlt {
	seen := map[string]bool{}
	var uniq [][]string
	for _, seq := range seqs {
		if len(seq) == 0 {
			continue
		}
		key := strings.Join(seq, "\x00")
		if !seen[key] {
			seen[key] = true
			uniq = append(uniq, seq)
		}
	}
	if len(uniq) == 0 {
		return nil
	}
	type group struct {
		head  string
		rems  [][]string
		order int
	}
	var groups []*group
	byHead := map[string]*group{}
	for idx, seq := range uniq {
		h := seq[0]
		g := byHead[h]
		if g == nil {
			g = &group{head: h, order: idx}
			byHead[h] = g
			groups = append(groups, g)
		}
		g.rems = append(g.rems, seq[1:])
	}
	out := make([]factoredAlt, 0, len(groups))
	for _, g := range groups {
		headOpt := termIsOptional(g.head)
		headMin := 1
		if headOpt || termIsLookahead(g.head) {
			headMin = 0
		}
		hm, ok := info[g.head]
		if !ok {
			if termIsLookahead(g.head) {
				hm = termMetrics{first: map[string]bool{}, minTok: 0, maxTok: 0}
			} else {
				hm = termMetrics{first: map[string]bool{g.head: true}, minTok: headMin, maxTok: 1}
			}
		}
		hasEmpty := false
		var nonEmpty [][]string
		for _, rem := range g.rems {
			if len(rem) == 0 {
				hasEmpty = true
			} else {
				nonEmpty = append(nonEmpty, rem)
			}
		}
		if len(nonEmpty) == 0 {
			out = append(out, factoredAlt{
				expr:         g.head,
				nullable:     headOpt || termIsLookahead(g.head),
				optionalHead: headOpt,
				minTok:       hm.minTok,
				maxTok:       hm.maxTok,
				minTerms:     headMin,
				first:        copyTokenSet(hm.first),
				order:        g.order,
			})
			continue
		}
		sub := factorTermAltsInternal(nonEmpty, info)
		subAnyNullable := false
		subMinTerms := -1
		subMinTok := -1
		subMaxTok := 0
		subFirst := map[string]bool{}
		subExprs := make([]string, 0, len(sub))
		for _, s := range sub {
			subExprs = append(subExprs, s.expr)
			if s.nullable {
				subAnyNullable = true
			}
			if subMinTerms == -1 || s.minTerms < subMinTerms {
				subMinTerms = s.minTerms
			}
			if subMinTok == -1 || s.minTok < subMinTok {
				subMinTok = s.minTok
			}
			if s.maxTok > subMaxTok {
				subMaxTok = s.maxTok
			}
			for tok := range s.first {
				subFirst[tok] = true
			}
		}
		if subMinTerms < 0 {
			subMinTerms = 0
		}
		if subMinTok < 0 {
			subMinTok = 0
		}
		var tailStr string
		tailNullable := hasEmpty || subAnyNullable
		if hasEmpty {
			if subAnyNullable {
				if len(subExprs) == 1 {
					tailStr = subExprs[0]
				} else {
					tailStr = "(" + strings.Join(subExprs, " | ") + ")"
				}
			} else {
				tailStr = groupForSuffix(subExprs) + "?"
			}
			subMinTerms = 0
			subMinTok = 0
		} else {
			if len(subExprs) == 1 {
				tailStr = subExprs[0]
			} else {
				tailStr = "(" + strings.Join(subExprs, " | ") + ")"
			}
		}
		branchFirst := copyTokenSet(hm.first)
		if headOpt || termIsLookahead(g.head) {
			for tok := range subFirst {
				branchFirst[tok] = true
			}
		}
		out = append(out, factoredAlt{
			expr:         g.head + " " + tailStr,
			nullable:     (headOpt || termIsLookahead(g.head)) && tailNullable,
			optionalHead: headOpt,
			minTok:       addTok(hm.minTok, subMinTok),
			maxTok:       addTok(hm.maxTok, subMaxTok),
			minTerms:     headMin + subMinTerms,
			first:        branchFirst,
			order:        g.order,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.nullable != b.nullable {
			return !a.nullable
		}
		if a.optionalHead != b.optionalHead {
			return !a.optionalHead
		}
		if a.minTok != b.minTok {
			return a.minTok > b.minTok
		}
		if a.maxTok != b.maxTok {
			return a.maxTok > b.maxTok
		}
		if a.minTerms != b.minTerms {
			return a.minTerms > b.minTerms
		}
		return a.order < b.order
	})
	return out
}

func emitNodeDecl(b *strings.Builder, name string, alts []string) {
	if len(alts) == 1 {
		fmt.Fprintf(b, "node %s = %s\n", name, alts[0])
		return
	}
	fmt.Fprintf(b, "node %s = {\n", name)
	for i, alt := range alts {
		if i == 0 {
			fmt.Fprintf(b, "    %s\n", alt)
		} else {
			fmt.Fprintf(b, "    | %s\n", alt)
		}
	}
	b.WriteString("}\n")
}

func groupForSuffix(alts []string) string {
	if len(alts) == 1 && !strings.Contains(alts[0], " ") {
		s := alts[0]
		if !strings.HasSuffix(s, "?") && !strings.HasSuffix(s, "*") && !strings.HasSuffix(s, "+") {
			return s
		}
	}
	return "(" + strings.Join(alts, " | ") + ")"
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
