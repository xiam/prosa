package yaccimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// SelectManifest configures deterministic root selection and pre-closure rule
// or alternative exclusions for slicing large Bison grammars.
type SelectManifest struct {
	// Roots overrides or supplies entry nonterminals when -roots is omitted.
	Roots []string `json:"roots,omitempty"`
	// ExcludeRules drops named productions and omits any alternative referencing
	// them before closure pruning.
	ExcludeRules []string `json:"excludeRules,omitempty"`
	// ExcludeAlts drops specific 0-based alternative indices from named
	// productions before closure pruning.
	ExcludeAlts map[string][]int `json:"excludeAlts,omitempty"`
	// ChoicePolicy optionally selects the target Prosa choice policy
	// ("first" or "longest").
	ChoicePolicy string `json:"choicePolicy,omitempty"`
}

// RetainedAltRef records a retained upstream alternative with its 0-based
// index in the original production and its 1-based source line.
type RetainedAltRef struct {
	AltIndex int `json:"altIndex"`
	Line     int `json:"line"`
}

// RetainedRuleRef records a reachable upstream production retained in the
// converted slice alongside its 1-based source line, kept/excluded 0-based
// alternative indices, and per-alternative source-line anchors.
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

// ExcludedAltRef records a specific upstream alternative omitted by the manifest
// (either directly via excludeAlts or transitively because it referenced an
// excluded rule).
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
	if dec.More() {
		return nil, fmt.Errorf("parse select manifest: trailing data after JSON object")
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
		Start:        g.Start,
		Tokens:       append([]TokenDecl(nil), g.Tokens...),
		Precedence:   make([]PrecTier, len(g.Precedence)),
		Productions:  make([]*Production, 0, len(g.Productions)),
		ByName:       make(map[string]*Production, len(g.Productions)),
		TokenAliases: make(map[string]Symbol, len(g.TokenAliases)),
	}
	for i, tier := range g.Precedence {
		out.Precedence[i] = PrecTier{
			Assoc:   tier.Assoc,
			Symbols: append([]Symbol(nil), tier.Symbols...),
			Line:    tier.Line,
		}
	}
	for k, v := range g.TokenAliases {
		out.TokenAliases[k] = v
	}
	for _, p := range g.Productions {
		cp := &Production{
			Name:         p.Name,
			Line:         p.Line,
			Alternatives: make([]Alternative, len(p.Alternatives)),
		}
		for j, alt := range p.Alternatives {
			cp.Alternatives[j] = Alternative{
				Symbols: append([]Symbol(nil), alt.Symbols...),
				Prec:    alt.Prec,
				Line:    alt.Line,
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

// applySelectManifest clones g, validates all manifest references, applies
// excludeRules and excludeAlts deterministically before closure pruning, and
// returns the filtered grammar plus exact exclusion reasons for every dropped
// rule and alternative.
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

	// Iteratively propagate exclusions when a production loses all alternatives.
	filtered := cloneGrammar(g)
	droppedAlts := map[string]map[int]string{} // rule -> altIdx -> reason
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
					if !sym.IsLiteral && excludedRuleSet[sym.Name] {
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

	// Build final filtered production list and record exclusion reasons.
	audit.droppedRuleReason = droppedRuleReason
	audit.droppedAlts = droppedAlts

	newProds := make([]*Production, 0, len(g.Productions))
	newByName := make(map[string]*Production, len(g.Productions))
	for _, orig := range g.Productions {
		if excludedRuleSet[orig.Name] {
			continue
		}
		cp := &Production{
			Name: orig.Name,
			Line: orig.Line,
		}
		for idx, alt := range orig.Alternatives {
			if reason := droppedAlts[orig.Name][idx]; reason != "" {
				continue
			}
			cp.Alternatives = append(cp.Alternatives, Alternative{
				Symbols: append([]Symbol(nil), alt.Symbols...),
				Prec:    alt.Prec,
				Line:    alt.Line,
			})
		}
		newProds = append(newProds, cp)
		newByName[cp.Name] = cp
	}

	filtered.Productions = newProds
	filtered.ByName = newByName

	return filtered, audit, nil
}

// buildManifestInventory reconciles every production and alternative of the
// original upstream grammar g against the manifest exclusions and final
// reachability closure. Every upstream production appears in either
// retainedRules or excludedRules, and every upstream alternative appears in
// either retainedRules[*].RetainedAlts or excludedAlts with its exact 1-based
// source line and disposition.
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
