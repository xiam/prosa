package gogen

import (
	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
)

func anyofAlternatives(e *f.Expr) []*f.Expr {
	return codegenir.AnyofAlternatives(e)
}

// hasPolicyChoice reports whether d emits a multi-arm First or Longest
// choice. The top-level alternatives of an anyof declaration form a p.All
// choice, so only choices nested inside those alternatives count.
func hasPolicyChoice(d *f.Declaration) bool {
	return codegenir.HasPolicyChoice(d)
}

// anyofBindingError refuses a host binding without slot and kind for an anyof
// declaration: LeafKit's All policy packs readings into a named slot.
func (g *generator) anyofBindingError(d *f.Declaration, b RuleBinding) error {
	if d.Kind != "anyof" || b.Slot != "" {
		return nil
	}
	return &BindingError{Err: g.fail(d, d.Expression, "anyof declaration %s requires a host rule binding with slot and kind", d.Name)}
}
