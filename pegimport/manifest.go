package pegimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// RelaxedSiteDecl explicitly acknowledges a reachable ~ (cut) or && (forced-error)
// site (either all sites in Rule when Line == 0, or the exact 1-based Line) with
// caller-supplied justification.
type RelaxedSiteDecl struct {
	Rule          string `json:"rule"`
	Line          int    `json:"line,omitempty"`
	Justification string `json:"justification"`
}

// SelectManifest configures deterministic root selection, pre-closure rule or
// alternative exclusions, optional target choice policy, and explicit
// site-level cut/forced-error relaxations.
type SelectManifest struct {
	Roots                   []string          `json:"roots,omitempty"`
	ExcludeRules            []string          `json:"excludeRules,omitempty"`
	ExcludeAlts             map[string][]int  `json:"excludeAlts,omitempty"`
	ChoicePolicy            string            `json:"choicePolicy,omitempty"`
	RelaxedCutRules         []RelaxedSiteDecl `json:"relaxedCutRules,omitempty"`
	RelaxedForcedErrorRules []RelaxedSiteDecl `json:"relaxedForcedErrorRules,omitempty"`
}

// RetainedAltRef records a retained upstream alternative with its 0-based
// index in the original rule and its 1-based source line.
type RetainedAltRef struct {
	AltIndex int `json:"altIndex"`
	Line     int `json:"line"`
}

// RetainedRuleRef records a reachable upstream rule retained in the converted
// slice alongside its 1-based source line, kept/excluded 0-based alternative
// indices, and per-alternative source-line anchors.
type RetainedRuleRef struct {
	Rule         string           `json:"rule"`
	Line         int              `json:"line"`
	KeptAlts     []int            `json:"keptAlts"`
	RetainedAlts []RetainedAltRef `json:"retainedAlts"`
	ExcludedAlts []int            `json:"excludedAlts,omitempty"`
}

// ExcludedRuleRef records an upstream rule omitted by the manifest or closure.
type ExcludedRuleRef struct {
	Rule   string `json:"rule"`
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// ExcludedAltRef records a specific upstream alternative omitted by the
// manifest (directly or transitively) or because its parent rule is unreachable.
type ExcludedAltRef struct {
	Rule     string `json:"rule"`
	AltIndex int    `json:"altIndex"`
	Line     int    `json:"line"`
	Reason   string `json:"reason"`
}

// ParseSelectManifest strictly decodes and validates a JSON selection manifest.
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
	for i, d := range m.RelaxedCutRules {
		if strings.TrimSpace(d.Rule) == "" {
			return nil, fmt.Errorf("parse select manifest: relaxedCutRules[%d] has empty rule name", i)
		}
		if d.Line < 0 {
			return nil, fmt.Errorf("parse select manifest: relaxedCutRules[%d] (%s) has negative line %d", i, d.Rule, d.Line)
		}
		if strings.TrimSpace(d.Justification) == "" {
			return nil, fmt.Errorf("parse select manifest: relaxedCutRules[%d] (%s) requires non-empty justification", i, d.Rule)
		}
	}
	for i, d := range m.RelaxedForcedErrorRules {
		if strings.TrimSpace(d.Rule) == "" {
			return nil, fmt.Errorf("parse select manifest: relaxedForcedErrorRules[%d] has empty rule name", i)
		}
		if d.Line < 0 {
			return nil, fmt.Errorf("parse select manifest: relaxedForcedErrorRules[%d] (%s) has negative line %d", i, d.Rule, d.Line)
		}
		if strings.TrimSpace(d.Justification) == "" {
			return nil, fmt.Errorf("parse select manifest: relaxedForcedErrorRules[%d] (%s) requires non-empty justification", i, d.Rule)
		}
	}
	return &m, nil
}

func cloneGrammar(g *Grammar) *Grammar {
	out := &Grammar{
		Directives:                append([]Directive(nil), g.Directives...),
		Rules:                     make([]*Rule, 0, len(g.Rules)),
		ByName:                    make(map[string]*Rule, len(g.Rules)),
		StrippedActions:           g.StrippedActions,
		StrippedBareCaptures:      g.StrippedBareCaptures,
		StrippedAnnotatedCaptures: g.StrippedAnnotatedCaptures,
	}
	for _, r := range g.Rules {
		cr := &Rule{
			Name:           r.Name,
			TypeAnnotation: r.TypeAnnotation,
			Memo:           r.Memo,
			Line:           r.Line,
			Alternatives:   make([]*Alternative, len(r.Alternatives)),
		}
		for i, alt := range r.Alternatives {
			cr.Alternatives[i] = &Alternative{
				Expr:      alt.Expr.Clone(),
				HasAction: alt.HasAction,
				Line:      alt.Line,
			}
		}
		out.Rules = append(out.Rules, cr)
		out.ByName[cr.Name] = cr
	}
	return out
}

type manifestAudit struct {
	droppedRuleReason map[string]string
	droppedAlts       map[string]map[int]string
}

// exprReferencedIdents returns every identifier referenced anywhere inside e.
func exprReferencedIdents(e *Expr) []string {
	var out []string
	var walk func(*Expr)
	walk = func(n *Expr) {
		if n == nil {
			return
		}
		if n.Kind == ExprIdent {
			out = append(out, n.Name)
		}
		for _, it := range n.Items {
			walk(it)
		}
		walk(n.Inner)
		walk(n.Sep)
		walk(n.Elem)
	}
	walk(e)
	return out
}

// applySelectManifest clones g, validates all manifest references, applies
// excludeRules and excludeAlts deterministically before closure pruning, and
// returns the filtered grammar plus exact exclusion reasons.
func applySelectManifest(g *Grammar, m *SelectManifest) (*Grammar, manifestAudit, error) {
	audit := manifestAudit{
		droppedRuleReason: map[string]string{},
		droppedAlts:       map[string]map[int]string{},
	}
	if m == nil {
		return cloneGrammar(g), audit, nil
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
		r := g.ByName[rule]
		if r == nil {
			return nil, audit, fmt.Errorf("select manifest: excludeAlts rule %q not found in grammar", rule)
		}
		if excludedAltSet[rule] == nil {
			excludedAltSet[rule] = map[int]bool{}
		}
		for _, idx := range idxs {
			if idx < 0 || idx >= len(r.Alternatives) {
				return nil, audit, fmt.Errorf("select manifest: excludeAlts index %d out of range for rule %q (has %d alternatives)", idx, rule, len(r.Alternatives))
			}
			excludedAltSet[rule][idx] = true
		}
	}

	for _, d := range m.RelaxedCutRules {
		if g.ByName[d.Rule] == nil {
			return nil, audit, fmt.Errorf("select manifest: relaxedCutRules rule %q not found in grammar", d.Rule)
		}
	}
	for _, d := range m.RelaxedForcedErrorRules {
		if g.ByName[d.Rule] == nil {
			return nil, audit, fmt.Errorf("select manifest: relaxedForcedErrorRules rule %q not found in grammar", d.Rule)
		}
	}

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

	// Iteratively propagate exclusions when an alternative references an excluded
	// rule or a rule loses all alternatives.
	changed := true
	for changed {
		changed = false
		for _, r := range g.Rules {
			if excludedRuleSet[r.Name] {
				continue
			}
			keptCount := 0
			for idx, alt := range r.Alternatives {
				if droppedAlts[r.Name] != nil && droppedAlts[r.Name][idx] != "" {
					continue
				}
				refExcluded := ""
				for _, ident := range exprReferencedIdents(alt.Expr) {
					if excludedRuleSet[ident] {
						refExcluded = ident
						break
					}
				}
				if refExcluded != "" {
					if droppedAlts[r.Name] == nil {
						droppedAlts[r.Name] = map[int]string{}
					}
					droppedAlts[r.Name][idx] = fmt.Sprintf("references excluded rule %s", refExcluded)
					changed = true
					continue
				}
				keptCount++
			}
			if keptCount == 0 && len(r.Alternatives) > 0 {
				excludedRuleSet[r.Name] = true
				droppedRuleReason[r.Name] = "all alternatives excluded"
				changed = true
			}
		}
	}

	audit.droppedRuleReason = droppedRuleReason
	audit.droppedAlts = droppedAlts

	filtered := &Grammar{
		Directives:                append([]Directive(nil), g.Directives...),
		Rules:                     make([]*Rule, 0, len(g.Rules)),
		ByName:                    make(map[string]*Rule, len(g.Rules)),
		StrippedActions:           g.StrippedActions,
		StrippedBareCaptures:      g.StrippedBareCaptures,
		StrippedAnnotatedCaptures: g.StrippedAnnotatedCaptures,
	}
	for _, orig := range g.Rules {
		if excludedRuleSet[orig.Name] {
			continue
		}
		cr := &Rule{
			Name:           orig.Name,
			TypeAnnotation: orig.TypeAnnotation,
			Memo:           orig.Memo,
			Line:           orig.Line,
		}
		for idx, alt := range orig.Alternatives {
			if reason := droppedAlts[orig.Name][idx]; reason != "" {
				continue
			}
			cr.Alternatives = append(cr.Alternatives, &Alternative{
				Expr:      alt.Expr.Clone(),
				HasAction: alt.HasAction,
				Line:      alt.Line,
			})
		}
		filtered.Rules = append(filtered.Rules, cr)
		filtered.ByName[cr.Name] = cr
	}
	return filtered, audit, nil
}

func buildManifestInventory(orig *Grammar, origInClosure map[string]bool, audit manifestAudit) ([]RetainedRuleRef, []ExcludedRuleRef, []ExcludedAltRef) {
	var retainedRules []RetainedRuleRef
	var excludedRules []ExcludedRuleRef
	var excludedAlts []ExcludedAltRef

	for _, origR := range orig.Rules {
		if origInClosure[origR.Name] {
			var keptIdxs []int
			var retainedAlts []RetainedAltRef
			var exclIdxs []int
			for idx, alt := range origR.Alternatives {
				if reason := audit.droppedAlts[origR.Name][idx]; reason != "" {
					exclIdxs = append(exclIdxs, idx)
					excludedAlts = append(excludedAlts, ExcludedAltRef{
						Rule:     origR.Name,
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
				Rule:         origR.Name,
				Line:         origR.Line,
				KeptAlts:     keptIdxs,
				RetainedAlts: retainedAlts,
				ExcludedAlts: exclIdxs,
			})
			continue
		}

		ruleReason := audit.droppedRuleReason[origR.Name]
		if ruleReason == "" {
			ruleReason = "unreachable from roots"
		}
		excludedRules = append(excludedRules, ExcludedRuleRef{
			Rule:   origR.Name,
			Line:   origR.Line,
			Reason: ruleReason,
		})
		for idx, alt := range origR.Alternatives {
			altReason := audit.droppedAlts[origR.Name][idx]
			if altReason == "" {
				altReason = ruleReason
			}
			excludedAlts = append(excludedAlts, ExcludedAltRef{
				Rule:     origR.Name,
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
