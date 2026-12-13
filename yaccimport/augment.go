package yaccimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// AugmentedToken is one external token identifier and its optional 1-based
// source line number supplied by a grammar augmentation adapter.
type AugmentedToken struct {
	Token string `json:"token"`
	Line  int    `json:"line,omitempty"`
}

// CategoryAugmentation describes grammar-neutral external rule/token category
// additions (such as keyword-category lists) merged into a parsed Bison grammar
// before reachability closure.
//
// RuleOrder defines the authoritative deterministic rule emission order, and
// each RuleTokens[rule] slice defines the authoritative per-rule emission order
// chosen by the producing adapter (core yaccimport never re-sorts RuleTokens).
type CategoryAugmentation struct {
	SourceName  string                      `json:"sourceName,omitempty"`
	InputSHA256 string                      `json:"inputSha256,omitempty"`
	RuleOrder   []string                    `json:"ruleOrder"`
	RuleTokens  map[string][]AugmentedToken `json:"ruleTokens"`
}

// AugmentationReportRef records one applied augmentation's provenance and its
// newly added productions and alternatives within the reachable closure.
type AugmentationReportRef struct {
	SourceName        string `json:"sourceName,omitempty"`
	InputSHA256       string `json:"inputSha256,omitempty"`
	AddedProductions  int    `json:"addedProductions"`
	AddedAlternatives int    `json:"addedAlternatives"`
}

// isValidBisonIdent reports whether s is a valid Bison/Yacc identifier
// (`[A-Za-z_.][A-Za-z0-9_.-]*`), rejecting whitespace, quotes, and punctuation.
func isValidBisonIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !(c == '_' || c == '.' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
		} else {
			if !(c == '_' || c == '.' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				return false
			}
		}
	}
	return true
}

// validateAugmentJSONStructure verifies that data contains exactly one JSON
// object with:
//   - no repeated member names in any JSON object at any nesting depth;
//   - exact canonical key spellings for fixed-schema objects (top-level
//     CategoryAugmentation keys: sourceName, inputSha256, ruleOrder, ruleTokens;
//     per-entry AugmentedToken keys: token, line), preventing encoding/json's
//     case-insensitive struct-tag matching from accepting or overwriting fields;
//   - case-sensitive rule names preserved inside the ruleTokens map.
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
			// Consume closing '}'.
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
			// Consume closing ']'.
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

// ParseCategoryAugmentation strictly parses a grammar-neutral
// CategoryAugmentation JSON document.
//
// It rejects unknown fields, non-canonical key casing on fixed-schema fields,
// repeated JSON object keys, trailing non-whitespace tokens, invalid Bison
// identifiers, duplicate/empty/orphan rules, empty token lists, and negative
// line numbers. An explicit non-empty inputSha256 is preserved as upstream
// source provenance; otherwise InputSHA256 defaults to SHA256Hex(data).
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
		if !isValidBisonIdent(r) {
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
			if !isValidBisonIdent(tok.Token) {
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

// ValidateStandaloneCategoryAugmentation verifies that every rule and token in
// aug is a valid, unreserved Prosa identifier suitable for standalone Prosa
// fragment emission without name sanitization, and that no declared token
// collides with a category rule name.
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

// EmitCategoryProsa emits pure Prosa node declarations for each non-empty rule
// in aug.RuleOrder using the exact caller-provided token order (deduplicating
// repeated tokens within each rule in first-occurrence order) and no
// dialect-specific file header.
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

// ApplyCategoryAugmentations merges one or more neutral category augmentations
// into a cloned Grammar without manifest exclusions.
func ApplyCategoryAugmentations(g *Grammar, augs []*CategoryAugmentation) *Grammar {
	out, _ := applyCategoryAugmentations(g, augs, nil, nil)
	return out
}

type augmentationAudit struct {
	// addedRuleOwner maps a synthesized rule name to the index in augs that created it.
	addedRuleOwner map[string]int
	// origAltCount records the upstream .y alternative count for rules touched by augmentations.
	origAltCount map[string]int
	// altOwners maps a rule name to the slice of augmentation indices for alternatives
	// appended after origAltCount[rule].
	altOwners map[string][]int
}

// validateCategoryAugmentationCollisions verifies that:
//   - no active (non-excluded) augmentation category rule collides with an
//     upstream declared terminal (%token, %term, %left/%right/%nonassoc,
//     %precedence, or %prec) or a predefined Bison built-in terminal (error,
//     YYEOF, YYerror, YYUNDEF);
//   - no active (non-excluded) augmentation token collides with a retained
//     grammar production or any active category rule declared across augs.
//
// Without these checks, emitting `node r = T` could either shadow an upstream
// terminal with a synthesized nonterminal or silently resolve T to a local
// nonterminal instead of an external token.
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
		"error":   true,
		"YYEOF":   true,
		"YYerror": true,
		"YYUNDEF": true,
	}
	for _, td := range g.Tokens {
		if !td.IsLiteral && td.Name != "" {
			upstreamTerminals[td.Name] = true
		}
	}
	for _, tier := range g.Precedence {
		for _, sym := range tier.Symbols {
			if !sym.IsLiteral && sym.Name != "" {
				upstreamTerminals[sym.Name] = true
			}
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
				return fmt.Errorf("category augmentation rule %q collides with upstream terminal %q", ruleName, ruleName)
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

// applyCategoryAugmentations merges augs into a cloned Grammar in slice order
// while respecting upstream manifest exclusions:
//   - Every token in every augmentation is declared in Grammar.Tokens in
//     augs -> RuleOrder -> RuleTokens[rule] order (deduplicated) before
//     exclusions apply, matching upstream declaration semantics.
//   - Rules in excludedRules are never synthesized or resurrected.
//   - Tokens in excludedTokensByRule[rule] are never re-appended to rule.
//   - Duplicate tokens within or across augmentations are skipped in order.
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

	// Pass 1: declare every augmentation token in Grammar.Tokens before
	// rule/alternative exclusions apply.
	for _, aug := range augs {
		if aug == nil {
			continue
		}
		for _, ruleName := range aug.RuleOrder {
			for _, tok := range aug.RuleTokens[ruleName] {
				if tok.Token == "" || tokenDeclared[tok.Token] {
					continue
				}
				cloned.Tokens = append(cloned.Tokens, TokenDecl{Name: tok.Token, Line: tok.Line})
				tokenDeclared[tok.Token] = true
			}
		}
	}

	// Pass 2: merge category productions and alternatives in authoritative order.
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
					if len(alt.Symbols) == 1 && !alt.Symbols[0].IsLiteral {
						present[alt.Symbols[0].Name] = true
					}
				}
				for _, tok := range entries {
					if tok.Token == "" || present[tok.Token] || exclToks[tok.Token] {
						continue
					}
					present[tok.Token] = true
					existing.Alternatives = append(existing.Alternatives, Alternative{
						Symbols: []Symbol{{Name: tok.Token, IsLiteral: false}},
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
					Symbols: []Symbol{{Name: tok.Token, IsLiteral: false}},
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
