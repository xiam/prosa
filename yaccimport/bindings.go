package yaccimport

import (
	"encoding/json"
	"fmt"
	"sort"
)

type tokenBindingOperand struct {
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	Pattern string `json:"pattern"`
}

type tokenBindingsFile struct {
	Operands     map[string]tokenBindingOperand `json:"operands"`
	DefaultRules map[string]any                 `json:"defaultRules"`
}

// GenerateTokenBindings emits deterministic Prosa host-bindings JSON mapping
// each external token name to its default LeafKit token operand binding
// (`p.Tok(p.Kind("<tok>"))` / `p.Kind("<tok>")`), directly consumable by
// `prosa generate-go -bindings` and `gogen.ReadBindings`.
//
// Duplicate token names are deduplicated deterministically. An empty
// externalTokens slice produces a valid empty bindings document.
func GenerateTokenBindings(externalTokens []string) ([]byte, error) {
	sorted := make([]string, 0, len(externalTokens))
	seen := make(map[string]bool, len(externalTokens))
	for _, tok := range externalTokens {
		if tok == "" {
			return nil, fmt.Errorf("generate token bindings: empty external token name")
		}
		if seen[tok] {
			continue
		}
		seen[tok] = true
		sorted = append(sorted, tok)
	}
	sort.Strings(sorted)

	doc := tokenBindingsFile{
		Operands:     make(map[string]tokenBindingOperand, len(sorted)),
		DefaultRules: map[string]any{},
	}
	for _, tok := range sorted {
		doc.Operands[tok] = tokenBindingOperand{
			Kind:    "token",
			Rule:    fmt.Sprintf("p.Tok(p.Kind(%q))", tok),
			Pattern: fmt.Sprintf("p.Kind(%q)", tok),
		}
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
