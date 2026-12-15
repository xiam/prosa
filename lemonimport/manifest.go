package lemonimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// SelectManifest configures deterministic root selection and pre-closure rule
// or alternative exclusions for slicing large Lemon grammars.
type SelectManifest struct {
	Roots        []string         `json:"roots,omitempty"`
	ExcludeRules []string         `json:"excludeRules,omitempty"`
	ExcludeAlts  map[string][]int `json:"excludeAlts,omitempty"`
	ChoicePolicy string           `json:"choicePolicy,omitempty"`
}

// ManifestSummaryCounts records lightweight reconciliation totals when a
// selection manifest is applied.
type ManifestSummaryCounts struct {
	RetainedProductions  int `json:"retainedProductions"`
	ExcludedProductions  int `json:"excludedProductions"`
	RetainedAlternatives int `json:"retainedAlternatives"`
	ExcludedAlternatives int `json:"excludedAlternatives"`
}

// RetainedAltRef records a retained upstream alternative with its 0-based
// index in the original production and its 1-based source line.
type RetainedAltRef struct {
	AltIndex int `json:"altIndex"`
	Line     int `json:"line"`
}

// RetainedRuleRef records a reachable upstream production retained in the
// converted slice alongside its 1-based source line and kept/excluded indices.
type RetainedRuleRef struct {
	Rule         string           `json:"rule"`
	Line         int              `json:"line"`
	KeptAlts     []int            `json:"keptAlts"`
	RetainedAlts []RetainedAltRef `json:"retainedAlts"`
	ExcludedAlts []int            `json:"excludedAlts,omitempty"`
}

// ExcludedRuleRef records an upstream production omitted by the manifest.
type ExcludedRuleRef struct {
	Rule   string `json:"rule"`
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// ExcludedAltRef records an upstream alternative omitted by the manifest.
type ExcludedAltRef struct {
	Rule     string `json:"rule"`
	AltIndex int    `json:"altIndex"`
	Line     int    `json:"line"`
	Reason   string `json:"reason"`
}

// ParseSelectManifest decodes and validates a JSON selection manifest.
func ParseSelectManifest(data []byte) (*SelectManifest, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m SelectManifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse select manifest: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("parse select manifest: trailing value after JSON object")
		}
		return nil, fmt.Errorf("parse select manifest: trailing data after JSON object: %w", err)
	}
	if m.ChoicePolicy != "" && m.ChoicePolicy != "first" && m.ChoicePolicy != "longest" {
		return nil, fmt.Errorf("parse select manifest: unsupported choicePolicy %q (expected first or longest)", m.ChoicePolicy)
	}
	for rule, idxs := range m.ExcludeAlts {
		if strings.TrimSpace(rule) == "" {
			return nil, fmt.Errorf("parse select manifest: empty rule name in excludeAlts")
		}
		for _, idx := range idxs {
			if idx < 0 {
				return nil, fmt.Errorf("parse select manifest: negative alternative index %d for rule %q", idx, rule)
			}
		}
	}
	return &m, nil
}

func cloneGrammar(g *Grammar) *Grammar {
	out := &Grammar{
		Filename:        g.Filename,
		Defines:         append([]string(nil), g.Defines...),
		Start:           g.Start,
		StartPos:        g.StartPos,
		Tokens:          append([]TokenDecl(nil), g.Tokens...),
		SymOrder:        make(map[string]int, len(g.SymOrder)),
		Precedence:      make([]PrecTier, len(g.Precedence)),
		TokenClasses:    make([]TokenClassDecl, len(g.TokenClasses)),
		ClassByName:     make(map[string]*TokenClassDecl, len(g.TokenClasses)),
		Fallbacks:       make([]FallbackDecl, len(g.Fallbacks)),
		FallbackMap:     make(map[string]string, len(g.FallbackMap)),
		Directives:      append([]DirectiveRef(nil), g.Directives...),
		StrippedAliases: g.StrippedAliases,
		StrippedActions: g.StrippedActions,
		Productions:     make([]*Production, 0, len(g.Productions)),
		ByName:          make(map[string]*Production, len(g.Productions)),
	}
	for i, tier := range g.Precedence {
		out.Precedence[i] = PrecTier{
			Level:   tier.Level,
			Assoc:   tier.Assoc,
			Symbols: append([]string(nil), tier.Symbols...),
			Pos:     tier.Pos,
		}
	}
	for i, tc := range g.TokenClasses {
		out.TokenClasses[i] = TokenClassDecl{
			Name:    tc.Name,
			Members: append([]string(nil), tc.Members...),
			Pos:     tc.Pos,
		}
		out.ClassByName[tc.Name] = &out.TokenClasses[i]
	}
	for i, fb := range g.Fallbacks {
		out.Fallbacks[i] = FallbackDecl{
			Target:  fb.Target,
			Sources: append([]string(nil), fb.Sources...),
			Pos:     fb.Pos,
		}
	}
	for k, v := range g.SymOrder {
		out.SymOrder[k] = v
	}
	for k, v := range g.FallbackMap {
		out.FallbackMap[k] = v
	}
	for _, p := range g.Productions {
		cp := &Production{
			Name:         p.Name,
			Line:         p.Line,
			Col:          p.Col,
			Alternatives: make([]Alternative, len(p.Alternatives)),
		}
		for j, alt := range p.Alternatives {
			syms := make([]RHSSymbol, len(alt.Symbols))
			for k, s := range alt.Symbols {
				syms[k] = RHSSymbol{
					Name:     s.Name,
					Members:  append([]string(nil), s.Members...),
					Alias:    s.Alias,
					Pos:      s.Pos,
					GuardNot: append([]string(nil), s.GuardNot...),
					Accepted: append([]string(nil), s.Accepted...),
				}
			}
			cp.Alternatives[j] = Alternative{
				Symbols:     syms,
				Prec:        alt.Prec,
				PrecPos:     alt.PrecPos,
				HasAction:   alt.HasAction,
				Line:        alt.Line,
				Col:         alt.Col,
				EndGuardNot: append([]string(nil), alt.EndGuardNot...),
			}
		}
		out.Productions = append(out.Productions, cp)
		out.ByName[cp.Name] = cp
	}
	return out
}

type manifestAudit struct {
	droppedRuleReason map[string]string
	droppedAlts       map[string]map[int]string
}

func applySelectManifest(g *Grammar, m *SelectManifest) (*Grammar, manifestAudit, error) {
	audit := manifestAudit{
		droppedRuleReason: map[string]string{},
		droppedAlts:       map[string]map[int]string{},
	}
	if m == nil {
		return g, audit, nil
	}

	excludedRuleSet := map[string]bool{}
	for _, r := range m.ExcludeRules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if g.ByName[r] == nil {
			return nil, audit, fmt.Errorf("select manifest: excluded rule %q not found in grammar", r)
		}
		excludedRuleSet[r] = true
	}

	excludedAltSet := map[string]map[int]bool{}
	for rule, idxs := range m.ExcludeAlts {
		p := g.ByName[rule]
		if p == nil {
			return nil, audit, fmt.Errorf("select manifest: excludeAlts rule %q not found in grammar", rule)
		}
		if excludedAltSet[rule] == nil {
			excludedAltSet[rule] = map[int]bool{}
		}
		for _, idx := range idxs {
			if idx < 0 || idx >= len(p.Alternatives) {
				return nil, audit, fmt.Errorf("select manifest: excludeAlts index %d out of range for rule %q (has %d alternatives)", idx, rule, len(p.Alternatives))
			}
			excludedAltSet[rule][idx] = true
		}
	}

	filtered := cloneGrammar(g)
	droppedAlts := map[string]map[int]string{}
	droppedRuleReason := map[string]string{}
	for r := range excludedRuleSet {
		droppedRuleReason[r] = "manifest excludeRules"
	}
	for r, idxs := range excludedAltSet {
		if droppedAlts[r] == nil {
			droppedAlts[r] = map[int]string{}
		}
		for idx := range idxs {
			droppedAlts[r][idx] = "manifest excludeAlts"
		}
	}

	changed := true
	for changed {
		changed = false
		for _, p := range g.Productions {
			if excludedRuleSet[p.Name] {
				continue
			}
			keptCount := 0
			for idx, alt := range p.Alternatives {
				if droppedAlts[p.Name] != nil && droppedAlts[p.Name][idx] != "" {
					continue
				}
				refExcluded := ""
				for _, sym := range alt.Symbols {
					if len(sym.Members) == 0 && excludedRuleSet[sym.Name] {
						refExcluded = sym.Name
						break
					}
				}
				if refExcluded != "" {
					if droppedAlts[p.Name] == nil {
						droppedAlts[p.Name] = map[int]string{}
					}
					droppedAlts[p.Name][idx] = fmt.Sprintf("references excluded rule %s", refExcluded)
					changed = true
					continue
				}
				keptCount++
			}
			if keptCount == 0 && len(p.Alternatives) > 0 {
				excludedRuleSet[p.Name] = true
				droppedRuleReason[p.Name] = "all alternatives excluded"
				changed = true
			}
		}
	}

	audit.droppedRuleReason = droppedRuleReason
	audit.droppedAlts = droppedAlts

	newProds := make([]*Production, 0, len(g.Productions))
	newByName := make(map[string]*Production, len(g.Productions))
	for _, orig := range filtered.Productions {
		if excludedRuleSet[orig.Name] {
			continue
		}
		cp := &Production{
			Name: orig.Name,
			Line: orig.Line,
			Col:  orig.Col,
		}
		for idx, alt := range orig.Alternatives {
			if reason := droppedAlts[orig.Name][idx]; reason != "" {
				continue
			}
			cp.Alternatives = append(cp.Alternatives, alt)
		}
		newProds = append(newProds, cp)
		newByName[cp.Name] = cp
	}

	filtered.Productions = newProds
	filtered.ByName = newByName
	return filtered, audit, nil
}

func buildManifestInventory(orig *Grammar, origInClosure map[string]bool, audit manifestAudit) ([]RetainedRuleRef, []ExcludedRuleRef, []ExcludedAltRef) {
	var retainedRules []RetainedRuleRef
	var excludedRules []ExcludedRuleRef
	var excludedAlts []ExcludedAltRef

	for _, origP := range orig.Productions {
		if origInClosure[origP.Name] {
			var keptIdxs []int
			var retainedAlts []RetainedAltRef
			var exclIdxs []int
			for idx, alt := range origP.Alternatives {
				if reason := audit.droppedAlts[origP.Name][idx]; reason != "" {
					exclIdxs = append(exclIdxs, idx)
					excludedAlts = append(excludedAlts, ExcludedAltRef{
						Rule:     origP.Name,
						AltIndex: idx,
						Line:     alt.Line,
						Reason:   reason,
					})
					continue
				}
				keptIdxs = append(keptIdxs, idx)
				retainedAlts = append(retainedAlts, RetainedAltRef{
					AltIndex: idx,
					Line:     alt.Line,
				})
			}
			retainedRules = append(retainedRules, RetainedRuleRef{
				Rule:         origP.Name,
				Line:         origP.Line,
				KeptAlts:     keptIdxs,
				RetainedAlts: retainedAlts,
				ExcludedAlts: exclIdxs,
			})
			continue
		}

		ruleReason := audit.droppedRuleReason[origP.Name]
		if ruleReason == "" {
			ruleReason = "unreachable from roots"
		}
		excludedRules = append(excludedRules, ExcludedRuleRef{
			Rule:   origP.Name,
			Line:   origP.Line,
			Reason: ruleReason,
		})
		for idx, alt := range origP.Alternatives {
			altReason := audit.droppedAlts[origP.Name][idx]
			if altReason == "" {
				altReason = ruleReason
			}
			excludedAlts = append(excludedAlts, ExcludedAltRef{
				Rule:     origP.Name,
				AltIndex: idx,
				Line:     alt.Line,
				Reason:   altReason,
			})
		}
	}

	sort.Slice(retainedRules, func(i, j int) bool {
		if retainedRules[i].Rule != retainedRules[j].Rule {
			return retainedRules[i].Rule < retainedRules[j].Rule
		}
		return retainedRules[i].Line < retainedRules[j].Line
	})
	sort.Slice(excludedRules, func(i, j int) bool {
		if excludedRules[i].Rule != excludedRules[j].Rule {
			return excludedRules[i].Rule < excludedRules[j].Rule
		}
		return excludedRules[i].Line < excludedRules[j].Line
	})
	sort.Slice(excludedAlts, func(i, j int) bool {
		if excludedAlts[i].Rule != excludedAlts[j].Rule {
			return excludedAlts[i].Rule < excludedAlts[j].Rule
		}
		if excludedAlts[i].AltIndex != excludedAlts[j].AltIndex {
			return excludedAlts[i].AltIndex < excludedAlts[j].AltIndex
		}
		return excludedAlts[i].Line < excludedAlts[j].Line
	})

	return retainedRules, excludedRules, excludedAlts
}
