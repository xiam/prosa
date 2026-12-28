// Package gogen generates ByteScan and LeafKit Go parsers from resolved Prosa.
package gogen

import (
	"encoding/json"
	"fmt"
	"io"
)

// Bindings supplies host Go expressions, never grammar source. Expressions run
// only in the generated consumer; the generator does not import the host.
type Bindings struct {
	Imports         map[string]string      `json:"imports,omitempty"`
	Prefix          string                 `json:"prefix,omitempty"`
	Operands        map[string]Operand     `json:"operands,omitempty"`
	Literals        map[string]string      `json:"literals,omitempty"`
	LiteralPatterns map[string]string      `json:"literalPatterns,omitempty"`
	DefaultRules    *DefaultRules          `json:"defaultRules,omitempty"`
	Rules           map[string]RuleBinding `json:"rules,omitempty"`
}

// DefaultRules configures opt-in automatic host bindings for node, anyof,
// root, and expr declarations omitted from Bindings.Rules.
type DefaultRules struct {
	SlotPrefix         string `json:"slotPrefix,omitempty"`
	KindPrefix         string `json:"kindPrefix,omitempty"`
	ChoicePolicy       string `json:"choicePolicy,omitempty"`
	Lookahead          int    `json:"lookahead,omitempty"`
	UnboundedLookahead bool   `json:"unboundedLookahead,omitempty"`
	Transparent        bool   `json:"transparent,omitempty"`
}

// BindingError marks a validation failure originating from host bindings.
// CheckMessage, when non-empty, supplies a binding-focused message for check
// callers while Error preserves Err unchanged for generate-go compatibility.
type BindingError struct {
	Err          error
	CheckMessage string
}

func (e *BindingError) Error() string { return e.Err.Error() }
func (e *BindingError) Unwrap() error { return e.Err }

// EntryRuleError marks a failure selecting an entry rule in the entry grammar.
type EntryRuleError struct{ Err error }

func (e *EntryRuleError) Error() string { return e.Err.Error() }
func (e *EntryRuleError) Unwrap() error { return e.Err }

type Operand struct {
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	Pattern string `json:"pattern,omitempty"`
}
type Parameter struct {
	Name string `json:"name"`
	Type string `json:"type"`
}
type Field struct {
	Operand string `json:"operand"`
	Shape   string `json:"shape"` // required, optional, list
}
type RuleBinding struct {
	Slot                  string              `json:"slot,omitempty"`
	Kind                  string              `json:"kind,omitempty"`
	Guard                 string              `json:"guard,omitempty"`
	Parameters            []Parameter         `json:"parameters,omitempty"`
	Arguments             []string            `json:"arguments,omitempty"`
	Fields                map[string]Field    `json:"fields,omitempty"`
	FieldOperands         map[string][]string `json:"fieldOperands,omitempty"`
	ExactToken            string              `json:"exactToken,omitempty"`
	RequiredTokens        []string            `json:"requiredTokens,omitempty"`
	RequireDirectCaptures []string            `json:"requireDirectCaptures,omitempty"`
	Lookahead             int                 `json:"lookahead,omitempty"`
	UnboundedLookahead    bool                `json:"unboundedLookahead,omitempty"`
	ChoicePolicy          string              `json:"choicePolicy,omitempty"`
}

// ReadBindings rejects misspelled fields and trailing JSON values.
func ReadBindings(r io.Reader) (*Bindings, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var b Bindings
	if err := d.Decode(&b); err != nil {
		return nil, &BindingError{Err: err}
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("trailing binding value")
		}
		return nil, &BindingError{Err: err}
	}
	return &b, nil
}
func (b *Bindings) External() map[string]string {
	m := map[string]string{}
	if b != nil {
		for n, v := range b.Operands {
			m[n] = v.Kind
		}
	}
	return m
}
