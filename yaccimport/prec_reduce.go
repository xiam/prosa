package yaccimport

import (
	"sort"
	"strings"
)

// LoweredNonOpPrecRef records a non-operator %prec reduction rule mechanically
// lowered by excluding continuation terminals from an implicit alias rule.
type LoweredNonOpPrecRef struct {
	Rule            string   `json:"rule"`
	AliasRule       string   `json:"aliasRule"`
	SynthesizedRule string   `json:"synthesizedRule"`
	ExcludedTokens  []string `json:"excludedTokens"`
}

// lowerNonOpPrecReductions mechanically lowers non-operator %prec reduction
// conflicts such as PostgreSQL's relation_expr_opt_alias:
//
//	relation_expr_opt_alias:
//	    relation_expr %prec UMINUS
//	  | relation_expr ColId
//	  | relation_expr AS ColId
//
// When a bare arm carrying %prec PREC competes with an implicit alias arm
// (same prefix + single nonterminal aliasRule), we inspect each reachable call
// site of P. Only call sites immediately followed by a terminal T whose Bison
// precedence is lower than PREC and that belongs to aliasRule's token union are
// rewritten to a narrowed clone `P__before_<T>` whose implicit alias arm uses
// `aliasRule_except_<T>` (keeping full aliasRule on explicit keyword-guarded
// arms like `AS ColId`). Non-conflicting callers (e.g. `DELETE FROM t set` or a
// standalone root) continue referencing the unmodified P with full aliasRule.
func lowerNonOpPrecReductions(g *Grammar, roots []string, skipRules map[string]bool) (*Grammar, []LoweredNonOpPrecRef, []PrecRuleRef) {
	reachable, inClosure := computeClosure(g, roots)
	pl := buildPrecLookup(g)
	cloned := cloneGrammar(g)
	var lowered []LoweredNonOpPrecRef

	// Helper: check if a nonterminal's union contains token sym (transitively
	// through single-symbol alternatives, like ColId -> unreserved_keyword -> SET).
	var unionContainsToken func(ruleName string, tok Symbol, visited map[string]bool) bool
	unionContainsToken = func(ruleName string, tok Symbol, visited map[string]bool) bool {
		if visited[ruleName] {
			return false
		}
		visited[ruleName] = true
		p := cloned.ByName[ruleName]
		if p == nil {
			return false
		}
		for _, alt := range p.Alternatives {
			if len(alt.Symbols) != 1 {
				continue
			}
			s := alt.Symbols[0]
			if s.IsLiteral == tok.IsLiteral && s.Name == tok.Name {
				return true
			}
			if !s.IsLiteral && cloned.ByName[s.Name] != nil {
				if unionContainsToken(s.Name, tok, visited) {
					return true
				}
			}
		}
		return false
	}

	// Helper: clone a union rule transitively omitting excluded tokens.
	// Key the cache by exact excluded symbol keys so distinct tokens that share
	// a sanitized identifier suffix (e.g. FOO-BAR vs FOO.BAR) never collide.
	synthCache := map[string]string{}
	var synthesizeWithoutTokens func(ruleName string, excl map[string]bool, suffix string) string
	synthesizeWithoutTokens = func(ruleName string, excl map[string]bool, suffix string) string {
		cacheKey := ruleName + "|" + strings.Join(sortedKeys(excl), ",")
		if cached, ok := synthCache[cacheKey]; ok {
			return cached
		}
		p := cloned.ByName[ruleName]
		if p == nil {
			return ruleName
		}
		actual := reserveSynthProd(cloned, ruleName+"_except_"+suffix, p.Line)
		synthCache[cacheKey] = actual
		var newAlts []Alternative
		for _, alt := range p.Alternatives {
			if len(alt.Symbols) == 1 {
				s := alt.Symbols[0]
				if excl[symPrecKey(s)] {
					continue
				}
				if !s.IsLiteral && cloned.ByName[s.Name] != nil {
					// Check if any excluded token is reachable inside this child union.
					childHasExcl := false
					for _, tokKey := range sortedKeys(excl) {
						tok := parsePrecKey(tokKey)
						if unionContainsToken(s.Name, tok, map[string]bool{}) {
							childHasExcl = true
							break
						}
					}
					if childHasExcl {
						subName := synthesizeWithoutTokens(s.Name, excl, suffix)
						newAlts = append(newAlts, Alternative{
							Symbols: []Symbol{{Name: subName}},
							Line:    alt.Line,
						})
						continue
					}
				}
			}
			newAlts = append(newAlts, Alternative{
				Symbols: append([]Symbol(nil), alt.Symbols...),
				Prec:    alt.Prec,
				Line:    alt.Line,
			})
		}
		setSynthProdAlts(cloned, actual, newAlts)
		return actual
	}

	for _, origP := range reachable {
		if skipRules[origP.Name] {
			continue
		}
		p := cloned.ByName[origP.Name]
		if p == nil {
			continue
		}
		// Find bare arm(s) with %prec.
		bareIdx := -1
		var barePrecLvl int
		var barePrecAssoc PrecAssoc
		for i, alt := range p.Alternatives {
			if alt.Prec == "" || len(alt.Symbols) == 0 {
				continue
			}
			lvl, assoc, ok := pl.altPrec(alt)
			if !ok {
				continue
			}
			// Check if another alternative has exact prefix alt.Symbols + 1 nonterminal.
			hasImplicitAlias := false
			for j, other := range p.Alternatives {
				if i == j || len(other.Symbols) != len(alt.Symbols)+1 {
					continue
				}
				if !symbolsPrefixEqual(alt.Symbols, other.Symbols) {
					continue
				}
				last := other.Symbols[len(other.Symbols)-1]
				if !last.IsLiteral && cloned.ByName[last.Name] != nil {
					hasImplicitAlias = true
					break
				}
			}
			if hasImplicitAlias {
				bareIdx = i
				barePrecLvl = lvl
				barePrecAssoc = assoc
				break
			}
		}
		if bareIdx < 0 {
			continue
		}

		bareSyms := p.Alternatives[bareIdx].Symbols
		// Identify all implicit-alias arms sharing bareSyms prefix.
		type aliasArm struct {
			altIdx    int
			aliasRule string
		}
		var aliasArms []aliasArm
		for j, other := range p.Alternatives {
			if j == bareIdx {
				continue
			}
			if len(other.Symbols) != len(bareSyms)+1 || !symbolsPrefixEqual(bareSyms, other.Symbols) {
				continue
			}
			aliasSym := other.Symbols[len(other.Symbols)-1]
			if aliasSym.IsLiteral || cloned.ByName[aliasSym.Name] == nil {
				continue
			}
			aliasArms = append(aliasArms, aliasArm{altIdx: j, aliasRule: aliasSym.Name})
		}
		if len(aliasArms) == 0 {
			continue
		}

		// Inspect every call site of p.Name in reachable callers. Rewrite ONLY
		// call sites immediately followed by a terminal on which Bison reduces
		// the bare arm (lower precedence, or equal precedence under %left) that
		// belongs to an implicit alias arm's union, using a scoped clone
		// `p.Name__before_<tok>`.
		narrowCache := map[string]string{}
		recorded := map[string]bool{}
		anyRewritten := false
		hasUnresolved := false
		for _, origCaller := range reachable {
			caller := cloned.ByName[origCaller.Name]
			if caller == nil {
				continue
			}
			for ai := range caller.Alternatives {
				syms := caller.Alternatives[ai].Symbols
				for i, sym := range syms {
					if sym.IsLiteral || sym.Name != p.Name || i+1 >= len(syms) {
						continue
					}
					next := syms[i+1]
					if !next.IsLiteral && inClosure[next.Name] {
						continue
					}
					tokLvl, tokAssoc, hasPrec := pl.tokenPrec(next)
					if !hasPrec {
						continue
					}
					reduces := tokLvl < barePrecLvl || (tokLvl == barePrecLvl && barePrecAssoc == PrecLeft && tokAssoc == PrecLeft)
					if !reduces {
						if tokLvl == barePrecLvl && barePrecAssoc == PrecNonAssoc {
							for _, aa := range aliasArms {
								if unionContainsToken(aa.aliasRule, next, map[string]bool{}) {
									hasUnresolved = true
									break
								}
							}
						}
						continue
					}
					tokKey := symPrecKey(next)
					// Check which implicit-alias arms contain next.
					conflicting := map[int]string{}
					for _, aa := range aliasArms {
						if unionContainsToken(aa.aliasRule, next, map[string]bool{}) {
							conflicting[aa.altIdx] = aa.aliasRule
						}
					}
					if len(conflicting) == 0 {
						continue
					}
					narrowName, ok := narrowCache[tokKey]
					if !ok {
						excl := map[string]bool{tokKey: true}
						suffix := sanitizeBase(next.Name)
						if suffix == "" {
							suffix = "tok"
						}
						narrowAlts := make([]Alternative, len(p.Alternatives))
						for k, origAlt := range p.Alternatives {
							cpAlt := Alternative{
								Symbols: append([]Symbol(nil), origAlt.Symbols...),
								Prec:    origAlt.Prec,
								Line:    origAlt.Line,
							}
							if k == bareIdx {
								cpAlt.Prec = ""
							}
							if aliasRule, isConf := conflicting[k]; isConf {
								synthName := synthesizeWithoutTokens(aliasRule, excl, suffix)
								cpAlt.Symbols[len(cpAlt.Symbols)-1] = Symbol{Name: synthName}
								recKey := p.Name + "|" + aliasRule + "|" + synthName + "|" + tokKey
								if !recorded[recKey] {
									recorded[recKey] = true
									lowered = append(lowered, LoweredNonOpPrecRef{
										Rule:            p.Name,
										AliasRule:       aliasRule,
										SynthesizedRule: synthName,
										ExcludedTokens:  []string{next.Name},
									})
								}
							}
							narrowAlts[k] = cpAlt
						}
						narrowName = addSynthProd(cloned, p.Name+"__before_"+suffix, p.Line, narrowAlts)
						narrowCache[tokKey] = narrowName
					}
					syms[i] = Symbol{Name: narrowName}
					anyRewritten = true
				}
			}
		}
		if anyRewritten && !hasUnresolved {
			p.Alternatives[bareIdx].Prec = ""
		}
	}

	// Collect any remaining unfactored non-operator %prec rules in the closure.
	newReach, _ := computeClosure(cloned, roots)
	var unfactored []PrecRuleRef
	for _, p := range newReach {
		if skipRules[p.Name] {
			continue
		}
		for _, alt := range p.Alternatives {
			if alt.Prec != "" {
				unfactored = append(unfactored, PrecRuleRef{
					Rule: p.Name,
					Line: alt.Line,
					Prec: alt.Prec,
				})
			}
		}
	}
	sort.Slice(lowered, func(i, j int) bool {
		if lowered[i].Rule != lowered[j].Rule {
			return lowered[i].Rule < lowered[j].Rule
		}
		return lowered[i].SynthesizedRule < lowered[j].SynthesizedRule
	})
	sort.Slice(unfactored, func(i, j int) bool {
		if unfactored[i].Rule != unfactored[j].Rule {
			return unfactored[i].Rule < unfactored[j].Rule
		}
		if unfactored[i].Line != unfactored[j].Line {
			return unfactored[i].Line < unfactored[j].Line
		}
		return unfactored[i].Prec < unfactored[j].Prec
	})

	return cloned, lowered, unfactored
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func parsePrecKey(key string) Symbol {
	if strings.HasPrefix(key, "lit:") {
		return Symbol{Name: strings.TrimPrefix(key, "lit:"), IsLiteral: true}
	}
	return Symbol{Name: strings.TrimPrefix(key, "id:"), IsLiteral: false}
}
