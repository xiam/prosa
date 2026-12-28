package yaccimport

import (
	"fmt"
	"sort"
	"strings"
)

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

// buildNameMap assigns deterministic, collision-free Prosa identifiers to every
// nonterminal and external terminal referenced in reachable.
func buildNameMap(reachable []*Production, inClosure map[string]bool) (map[string]string, map[string]string) {
	return buildNameMapWithExprs(reachable, inClosure, nil)
}

func buildNameMapWithExprs(reachable []*Production, inClosure map[string]bool, exprSpecs map[string]ExprSpec) (map[string]string, map[string]string) {
	allSyms := map[string]bool{}
	for _, p := range reachable {
		allSyms[p.Name] = true
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			allSyms[spec.Atom] = true
			for _, op := range spec.Ops {
				if !op.Token.IsLiteral {
					allSyms[op.Token.Name] = true
				}
				for _, alt := range op.TailAlts {
					for _, sym := range alt {
						if !sym.IsLiteral {
							allSyms[sym.Name] = true
						}
					}
				}
			}
			continue
		}
		for _, alt := range p.Alternatives {
			for _, sym := range alt.Symbols {
				if !sym.IsLiteral {
					allSyms[sym.Name] = true
				}
			}
		}
	}

	sorted := make([]string, 0, len(allSyms))
	for name := range allSyms {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	// First claim all already-valid, unreserved identifiers.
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

type termMetrics struct {
	first  map[string]bool
	minTok int
	maxTok int
}

// emitProsa emits a deterministic rootless Prosa grammar fragment for a
// compilable closure.
func emitProsa(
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
	nameMap map[string]string,
	first map[string]map[string]bool,
	minNonEmpty map[string]int,
	maxToks map[string]int,
) (string, error) {
	rootSet := map[string]bool{}
	for _, r := range roots {
		rootSet[r] = true
	}

	// Track which names are already taken so nullable-root helper names never collide.
	usedNames := map[string]bool{}
	for _, mapped := range nameMap {
		usedNames[mapped] = true
	}
	// If a root rule is nullable (and not purely empty), emit its non-empty core
	// as <name>_nonempty and the root itself as `node <name> = <name>_nonempty?`.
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

	formatSym := func(sym Symbol) (string, error) {
		if sym.IsLiteral {
			rendered, err := formatProsaString(sym.Name)
			if err != nil {
				return "", err
			}
			if _, ok := termInfo[rendered]; !ok {
				termInfo[rendered] = termMetrics{
					first:  map[string]bool{termKey(sym, nameMap): true},
					minTok: 1,
					maxTok: 1,
				}
			}
			return rendered, nil
		}
		if inClosure[sym.Name] {
			return coreName[sym.Name], nil
		}
		rendered := nameMap[sym.Name]
		if _, ok := termInfo[rendered]; !ok {
			termInfo[rendered] = termMetrics{
				first:  map[string]bool{termKey(sym, nameMap): true},
				minTok: 1,
				maxTok: 1,
			}
		}
		return rendered, nil
	}

	// expandSeqNonEmptyTerms converts a Bison symbol sequence into zero or more
	// guaranteed non-empty Prosa term sequences representing its exact
	// non-empty language.
	expandSeqNonEmptyTerms := func(syms []Symbol) ([][]string, error) {
		filtered := make([]Symbol, 0, len(syms))
		for _, s := range syms {
			if !s.IsLiteral && inClosure[s.Name] && purelyEmpty[s.Name] {
				continue
			}
			filtered = append(filtered, s)
		}
		if len(filtered) == 0 {
			return nil, nil
		}
		hasRequired := false
		for _, s := range filtered {
			if s.IsLiteral || !inClosure[s.Name] || !nullable[s.Name] {
				hasRequired = true
				break
			}
		}
		if hasRequired {
			// Under choicePolicy == "longest", expand nullable rules flagged in
			// expandOptRules into explicit present/absent branches (no p.Opt commit!).
			branches := [][]string{{}}
			for _, s := range filtered {
				rendered, err := formatSym(s)
				if err != nil {
					return nil, err
				}
				if !s.IsLiteral && inClosure[s.Name] && nullable[s.Name] {
					if choicePolicy == "longest" && expandOptRules[s.Name] {
						next := make([][]string, 0, len(branches)*2)
						for _, br := range branches {
							withS := append(append([]string(nil), br...), rendered)
							withoutS := append([]string(nil), br...)
							next = append(next, withS, withoutS)
						}
						branches = next
					} else {
						for i := range branches {
							branches[i] = append(branches[i], rendered+"?")
						}
					}
				} else {
					for i := range branches {
						branches[i] = append(branches[i], rendered)
					}
				}
			}
			return branches, nil
		}

		// All symbols in filtered are nullable nonterminals: emit exact non-empty
		// expansion (s_0 s_1? ... | s_1 s_2? ... | ... | s_{k-1}).
		rendered := make([]string, len(filtered))
		for i, s := range filtered {
			r, err := formatSym(s)
			if err != nil {
				return nil, err
			}
			rendered[i] = r
		}
		branches := make([][]string, 0, len(filtered))
		for i := range filtered {
			parts := make([]string, 0, len(filtered)-i)
			parts = append(parts, rendered[i])
			for j := i + 1; j < len(filtered); j++ {
				parts = append(parts, rendered[j]+"?")
			}
			branches = append(branches, parts)
		}
		return branches, nil
	}

	formatSeqs := func(seqs [][]string) []string {
		if choicePolicy == "longest" {
			// Under p.Longest, emit explicit choice alternatives rather than
			// prefix-factoring A B | A into A B? (p.Opt commits on partial progress
			// in LeafKit v0.1.1, whereas p.Choose(p.Longest, ...) rolls back cleanly).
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
	b.WriteString("// Generated by yacc2prosa; DO NOT EDIT.\n")
	b.WriteString("// Roots: " + strings.Join(roots, ", ") + "\n")
	b.WriteString("// Compile with: prosa generate-go -choice-policy longest\n\n")

	for _, p := range reachable {
		if spec, isExpr := exprSpecs[p.Name]; isExpr {
			rendered, err := formatExprSpec(spec, nameMap)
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
				expanded, err := expandSeqNonEmptyTerms(ba)
				if err != nil {
					return "", err
				}
				baseSeqs = append(baseSeqs, expanded...)
			}
			var tailSeqs [][]string
			for _, ta := range spec.tails {
				expanded, err := expandSeqNonEmptyTerms(ta)
				if err != nil {
					return "", err
				}
				tailSeqs = append(tailSeqs, expanded...)
			}
			baseExprs := formatSeqs(baseSeqs)
			tailExprs := formatSeqs(tailSeqs)

			if choicePolicy == "longest" && longestListRules[p.Name] && len(tailExprs) > 0 {
				// Emit consuming right-recursive p.Longest tail helper so partial
				// progress on tail rolls back cleanly before FOLLOW!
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
					alts = []string{tailHelper}
				} else {
					basePart := strings.Join(baseExprs, " | ")
					if len(baseExprs) > 1 {
						basePart = "(" + basePart + ")"
					}
					alts = append(alts, basePart+" "+tailHelper, basePart)
					if baseCanBeEmpty {
						alts = append(alts, tailHelper)
					}
				}
			} else {
				tailGroup := groupForSuffix(tailExprs)
				switch {
				case len(tailExprs) == 0:
					alts = baseExprs
				case len(baseExprs) == 0:
					// L: /*EMPTY*/ | L tail  => non-empty core is tail+
					alts = []string{tailGroup + "+"}
				case len(baseExprs) == 1 && len(tailExprs) == 1 && baseExprs[0] == tailExprs[0]:
					// L: X | L X  => X+
					alts = []string{tailGroup + "+"}
				default:
					basePart := strings.Join(baseExprs, " | ")
					if len(baseExprs) > 1 {
						basePart = "(" + basePart + ")"
					}
					alts = append(alts, basePart+" "+tailGroup+"*")
					if baseCanBeEmpty {
						alts = append(alts, tailGroup+"+")
					}
				}
			}
		} else {
			var seqs [][]string
			for _, alt := range p.Alternatives {
				expanded, err := expandSeqNonEmptyTerms(alt.Symbols)
				if err != nil {
					return "", err
				}
				seqs = append(seqs, expanded...)
			}
			alts = formatSeqs(seqs)
		}

		alts = dedupeStrings(alts)
		if len(alts) == 0 {
			continue
		}

		emitNodeDecl(&b, coreName[p.Name], alts)
		if rootSet[p.Name] && nullable[p.Name] {
			emitNodeDecl(&b, nameMap[p.Name], []string{coreName[p.Name] + "?"})
		}
	}

	return b.String(), nil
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

// factorTermAltsInternal performs deterministic left-prefix factoring over
// sequences of Prosa terms and orders branches using exact terminal lengths so
// longer/more-specific continuations precede shorter branches (complementing
// prosa generate-go -choice-policy longest).
func factorTermAltsInternal(seqs [][]string, info map[string]termMetrics) []factoredAlt {
	// Deduplicate exact term sequences preserving first-seen order.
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
		if headOpt {
			headMin = 0
		}
		hm, ok := info[g.head]
		if !ok {
			hm = termMetrics{
				first:  map[string]bool{g.head: true},
				minTok: headMin,
				maxTok: 1,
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
				nullable:     headOpt,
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
				// One of the sub-branches already matches empty, so avoid redundant '?'.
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
		if headOpt {
			for tok := range subFirst {
				branchFirst[tok] = true
			}
		}

		out = append(out, factoredAlt{
			expr:         g.head + " " + tailStr,
			nullable:     headOpt && tailNullable,
			optionalHead: headOpt,
			minTok:       addTok(hm.minTok, subMinTok),
			maxTok:       addTok(hm.maxTok, subMaxTok),
			minTerms:     headMin + subMinTerms,
			first:        branchFirst,
			order:        g.order,
		})
	}

	// Deterministic specificity order for ordered choice:
	// 1) non-nullable before nullable
	// 2) required head before optional head
	// 3) longer minimum terminal length before shorter (handles indirect rules like long: A B before short: A)
	// 4) longer maximum terminal length on ties
	// 5) longer minimum required term count before shorter
	// 6) original source order on ties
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
		// Single atomic symbol or literal (not already suffixed).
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

// formatProsaString encodes a decoded literal using Prosa's supported string
// escape repertoire (\", \\, \n, \r, \t, plus direct UTF-8 scalars).
func formatProsaString(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("empty string literal cannot be emitted in a Prosa node rule")
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}
