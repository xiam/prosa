package lemonimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// AugmentedToken is one external token identifier and its optional 1-based line.
type AugmentedToken struct {
	Token string `json:"token"`
	Line  int    `json:"line,omitempty"`
}

// CategoryAugmentation describes grammar-neutral external rule/token category
// additions merged into a parsed Lemon grammar before closure extraction.
type CategoryAugmentation struct {
	SourceName  string                      `json:"sourceName,omitempty"`
	InputSHA256 string                      `json:"inputSha256,omitempty"`
	RuleOrder   []string                    `json:"ruleOrder"`
	RuleTokens  map[string][]AugmentedToken `json:"ruleTokens"`
}

// AugmentationReportRef records one applied augmentation's provenance and additions.
type AugmentationReportRef struct {
	SourceName        string `json:"sourceName,omitempty"`
	InputSHA256       string `json:"inputSha256,omitempty"`
	AddedProductions  int    `json:"addedProductions"`
	AddedAlternatives int    `json:"addedAlternatives"`
}

func validateAugmentJSONStructure(data []byte) error {
	topAllowed := map[string]bool{
		"sourceName":  true,
		"inputSha256": true,
		"ruleOrder":   true,
		"ruleTokens":  true,
	}
	tokenAllowed := map[string]bool{
		"token": true,
		"line":  true,
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func(tok json.Token, ctx string) error
	walk = func(tok json.Token, ctx string) error {
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				kTok, err := dec.Token()
				if err != nil {
					return err
				}
				key, ok := kTok.(string)
				if !ok {
					return fmt.Errorf("expected JSON object key, got %v", kTok)
				}
				if seen[key] {
					return fmt.Errorf("duplicate JSON object key %q", key)
				}
				seen[key] = true
				switch ctx {
				case "top":
					if !topAllowed[key] {
						return fmt.Errorf("unknown or non-canonical top-level key %q", key)
					}
				case "token":
					if !tokenAllowed[key] {
						return fmt.Errorf("unknown or non-canonical token entry key %q", key)
					}
				}
				vTok, err := dec.Token()
				if err != nil {
					return err
				}
				childCtx := "any"
				switch ctx {
				case "top":
					if key == "ruleTokens" {
						childCtx = "ruleTokens"
					}
				case "ruleTokens":
					childCtx = "tokenList"
				}
				if err := walk(vTok, childCtx); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
		case '[':
			elCtx := "any"
			if ctx == "tokenList" {
				elCtx = "token"
			}
			for dec.More() {
				elTok, err := dec.Token()
				if err != nil {
					return err
				}
				if err := walk(elTok, elCtx); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
		}
		return nil
	}

	first, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := first.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("expected top-level JSON object")
	}
	if err := walk(first, "top"); err != nil {
		return err
	}
	if extra, err := dec.Token(); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected trailing JSON token %v", extra)
	}
	return nil
}

// ParseCategoryAugmentation strictly parses a CategoryAugmentation JSON document.
func ParseCategoryAugmentation(data []byte) (*CategoryAugmentation, error) {
	if err := validateAugmentJSONStructure(data); err != nil {
		return nil, fmt.Errorf("parse category augmentation: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var aug CategoryAugmentation
	if err := dec.Decode(&aug); err != nil {
		return nil, fmt.Errorf("parse category augmentation: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("parse category augmentation: trailing data: %w", err)
		}
		return nil, fmt.Errorf("parse category augmentation: unexpected trailing JSON value")
	}

	if len(aug.RuleOrder) == 0 {
		return nil, fmt.Errorf("parse category augmentation: ruleOrder must be non-empty")
	}
	seenRule := make(map[string]bool, len(aug.RuleOrder))
	for _, r := range aug.RuleOrder {
		if !isValidLemonIdent(r) {
			return nil, fmt.Errorf("parse category augmentation: invalid rule identifier %q", r)
		}
		if seenRule[r] {
			return nil, fmt.Errorf("parse category augmentation: duplicate rule %q in ruleOrder", r)
		}
		seenRule[r] = true
		toks := aug.RuleTokens[r]
		if len(toks) == 0 {
			return nil, fmt.Errorf("parse category augmentation: rule %q has no tokens in ruleTokens", r)
		}
		for i, tok := range toks {
			if !isValidLemonIdent(tok.Token) {
				return nil, fmt.Errorf("parse category augmentation: rule %q token[%d] has invalid identifier %q", r, i, tok.Token)
			}
			if tok.Line < 0 {
				return nil, fmt.Errorf("parse category augmentation: rule %q token %q has negative line %d", r, tok.Token, tok.Line)
			}
		}
	}
	for _, r := range aug.RuleOrder {
		for _, tok := range aug.RuleTokens[r] {
			if seenRule[tok.Token] {
				return nil, fmt.Errorf("parse category augmentation: rule %q token %q collides with category rule %q", r, tok.Token, tok.Token)
			}
		}
	}
	for r := range aug.RuleTokens {
		if !seenRule[r] {
			return nil, fmt.Errorf("parse category augmentation: ruleTokens key %q is missing from ruleOrder", r)
		}
	}
	if aug.InputSHA256 == "" {
		aug.InputSHA256 = SHA256Hex(data)
	}
	return &aug, nil
}

// ValidateStandaloneCategoryAugmentation verifies standalone Prosa safety.
func ValidateStandaloneCategoryAugmentation(aug *CategoryAugmentation) error {
	if aug == nil || len(aug.RuleOrder) == 0 {
		return fmt.Errorf("standalone category augmentation: ruleOrder must be non-empty")
	}
	seenRule := make(map[string]bool, len(aug.RuleOrder))
	for _, r := range aug.RuleOrder {
		if !validProsaIdent(r) {
			return fmt.Errorf("standalone category augmentation: rule %q is not a valid unreserved Prosa identifier", r)
		}
		if seenRule[r] {
			return fmt.Errorf("standalone category augmentation: duplicate rule %q in ruleOrder", r)
		}
		seenRule[r] = true
	}
	for _, r := range aug.RuleOrder {
		for _, tok := range aug.RuleTokens[r] {
			if !validProsaIdent(tok.Token) {
				return fmt.Errorf("standalone category augmentation: rule %q token %q is not a valid unreserved Prosa identifier", r, tok.Token)
			}
			if seenRule[tok.Token] {
				return fmt.Errorf("standalone category augmentation: rule %q token %q collides with category rule %q", r, tok.Token, tok.Token)
			}
		}
	}
	return nil
}

// EmitCategoryProsa renders pure Prosa node declarations for standalone augment output.
func EmitCategoryProsa(aug *CategoryAugmentation) string {
	if aug == nil {
		return ""
	}
	var b strings.Builder
	for _, ruleName := range aug.RuleOrder {
		entries := aug.RuleTokens[ruleName]
		if len(entries) == 0 {
			continue
		}
		seen := make(map[string]bool, len(entries))
		alts := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.Token == "" || seen[e.Token] {
				continue
			}
			seen[e.Token] = true
			alts = append(alts, e.Token)
		}
		if len(alts) == 0 {
			continue
		}
		b.WriteString("\n")
		emitNodeDecl(&b, ruleName, alts)
	}
	return b.String()
}

type augmentationAudit struct {
	addedRuleOwner map[string]int
	origAltCount   map[string]int
	altOwners      map[string][]int
}

func validateCategoryAugmentationCollisions(
	g *Grammar,
	augs []*CategoryAugmentation,
	excludedRules map[string]bool,
	excludedTokensByRule map[string]map[string]bool,
) error {
	if g == nil || len(augs) == 0 {
		return nil
	}
	upstreamTerminals := map[string]bool{
		"error": true,
	}
	for _, td := range g.Tokens {
		if td.Name != "" {
			upstreamTerminals[td.Name] = true
		}
	}
	for _, tier := range g.Precedence {
		for _, sym := range tier.Symbols {
			if sym != "" {
				upstreamTerminals[sym] = true
			}
		}
	}
	for _, tc := range g.TokenClasses {
		upstreamTerminals[tc.Name] = true
		for _, mem := range tc.Members {
			upstreamTerminals[mem] = true
		}
	}
	for _, p := range g.Productions {
		for _, alt := range p.Alternatives {
			if alt.Prec != "" && g.ByName[alt.Prec] == nil {
				upstreamTerminals[alt.Prec] = true
			}
		}
	}

	activeRules := make(map[string]bool, len(g.ByName))
	for name := range g.ByName {
		activeRules[name] = true
	}
	for _, aug := range augs {
		if aug == nil {
			continue
		}
		for _, ruleName := range aug.RuleOrder {
			if excludedRules[ruleName] {
				continue
			}
			exclToks := excludedTokensByRule[ruleName]
			hasActiveTok := false
			for _, tok := range aug.RuleTokens[ruleName] {
				if tok.Token != "" && !exclToks[tok.Token] {
					hasActiveTok = true
					break
				}
			}
			if !hasActiveTok {
				continue
			}
			if upstreamTerminals[ruleName] {
				return fmt.Errorf("category augmentation rule %q collides with upstream terminal or token class %q", ruleName, ruleName)
			}
			activeRules[ruleName] = true
		}
	}
	for _, aug := range augs {
		if aug == nil {
			continue
		}
		for _, ruleName := range aug.RuleOrder {
			if excludedRules[ruleName] {
				continue
			}
			exclToks := excludedTokensByRule[ruleName]
			for _, tok := range aug.RuleTokens[ruleName] {
				if tok.Token == "" || exclToks[tok.Token] {
					continue
				}
				if activeRules[tok.Token] {
					return fmt.Errorf("category augmentation rule %q token %q collides with grammar production %q", ruleName, tok.Token, tok.Token)
				}
			}
		}
	}
	return nil
}

func applyCategoryAugmentations(
	g *Grammar,
	augs []*CategoryAugmentation,
	excludedRules map[string]bool,
	excludedTokensByRule map[string]map[string]bool,
) (*Grammar, augmentationAudit) {
	audit := augmentationAudit{
		addedRuleOwner: map[string]int{},
		origAltCount:   map[string]int{},
		altOwners:      map[string][]int{},
	}
	if g == nil || len(augs) == 0 {
		return g, audit
	}
	hasAny := false
	for _, aug := range augs {
		if aug != nil {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return g, audit
	}

	cloned := cloneGrammar(g)
	tokenDeclared := make(map[string]bool, len(cloned.Tokens))
	for _, td := range cloned.Tokens {
		tokenDeclared[td.Name] = true
	}

	for _, aug := range augs {
		if aug == nil {
			continue
		}
		for _, ruleName := range aug.RuleOrder {
			for _, tok := range aug.RuleTokens[ruleName] {
				if tok.Token == "" || tokenDeclared[tok.Token] {
					continue
				}
				cloned.Tokens = append(cloned.Tokens, TokenDecl{Name: tok.Token, Pos: Pos{File: g.Filename, Line: tok.Line}})
				tokenDeclared[tok.Token] = true
			}
		}
	}

	for augIdx, aug := range augs {
		if aug == nil {
			continue
		}
		for _, ruleName := range aug.RuleOrder {
			entries := aug.RuleTokens[ruleName]
			if len(entries) == 0 || excludedRules[ruleName] {
				continue
			}
			exclToks := excludedTokensByRule[ruleName]
			if existing, ok := cloned.ByName[ruleName]; ok {
				if _, seen := audit.origAltCount[ruleName]; !seen {
					audit.origAltCount[ruleName] = len(existing.Alternatives)
				}
				present := make(map[string]bool, len(existing.Alternatives))
				for _, alt := range existing.Alternatives {
					if len(alt.Symbols) == 1 && len(alt.Symbols[0].Members) == 0 {
						present[alt.Symbols[0].Name] = true
					}
				}
				for _, tok := range entries {
					if tok.Token == "" || present[tok.Token] || exclToks[tok.Token] {
						continue
					}
					present[tok.Token] = true
					existing.Alternatives = append(existing.Alternatives, Alternative{
						Symbols: []RHSSymbol{{Name: tok.Token, Pos: Pos{File: g.Filename, Line: tok.Line}}},
						Line:    tok.Line,
					})
					audit.altOwners[ruleName] = append(audit.altOwners[ruleName], augIdx)
				}
				continue
			}

			seenTok := make(map[string]bool, len(entries))
			alts := make([]Alternative, 0, len(entries))
			firstLine := 0
			for _, tok := range entries {
				if tok.Token == "" || seenTok[tok.Token] || exclToks[tok.Token] {
					continue
				}
				seenTok[tok.Token] = true
				if len(alts) == 0 {
					firstLine = tok.Line
				}
				alts = append(alts, Alternative{
					Symbols: []RHSSymbol{{Name: tok.Token, Pos: Pos{File: g.Filename, Line: tok.Line}}},
					Line:    tok.Line,
				})
				audit.altOwners[ruleName] = append(audit.altOwners[ruleName], augIdx)
			}
			if len(alts) == 0 {
				continue
			}
			p := &Production{Name: ruleName, Line: firstLine, Alternatives: alts}
			cloned.Productions = append(cloned.Productions, p)
			cloned.ByName[ruleName] = p
			audit.addedRuleOwner[ruleName] = augIdx
			audit.origAltCount[ruleName] = 0
		}
	}

	return cloned, audit
}
