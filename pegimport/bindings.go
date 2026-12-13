package pegimport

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

type defaultRulesBinding struct {
	ChoicePolicy       string `json:"choicePolicy,omitempty"`
	UnboundedLookahead bool   `json:"unboundedLookahead,omitempty"`
}

type tokenBindingsFile struct {
	Operands     map[string]tokenBindingOperand `json:"operands"`
	DefaultRules defaultRulesBinding            `json:"defaultRules"`
}

// GenerateTokenBindings emits deterministic Prosa host-bindings JSON mapping
// each external token (including independent single-quoted SQ_* and
// double-quoted DQ_* literal identities) to its default LeafKit token operand
// (`p.Tok(p.Kind("<tok>"))` / `p.Kind("<tok>")`) and configuring defaultRules
// with `choicePolicy: "first"` + `unboundedLookahead: true` when choicePolicy
// is "" or "first", or `choicePolicy: "longest"` when choicePolicy is "longest".
func GenerateTokenBindings(externalTokens []string, choicePolicy string) ([]byte, error) {
	if choicePolicy == "" {
		choicePolicy = "first"
	}
	if choicePolicy != "first" && choicePolicy != "longest" {
		return nil, fmt.Errorf("generate token bindings: unsupported choice policy %q (expected first or longest)", choicePolicy)
	}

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

	dr := defaultRulesBinding{ChoicePolicy: choicePolicy}
	if choicePolicy == "first" {
		dr.UnboundedLookahead = true
	}

	doc := tokenBindingsFile{
		Operands:     make(map[string]tokenBindingOperand, len(sorted)),
		DefaultRules: dr,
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
