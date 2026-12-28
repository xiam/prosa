package gogen

import (
	"strconv"

	f "github.com/xiam/prosa/fragments"
)

func anyofAlternatives(e *f.Expr) []*f.Expr {
	for e.Kind == f.ExprKind("body") && len(e.Children) == 1 {
		e = e.Children[0]
	}
	if e.Kind == f.Choice {
		return e.Children
	}
	return []*f.Expr{e}
}

// hasPolicyChoice reports whether d emits a multi-arm First or Longest
// choice. The top-level alternatives of an anyof declaration form a p.All
// choice, so only choices nested inside those alternatives count.
func hasPolicyChoice(d *f.Declaration) bool {
	if d.Kind != "anyof" {
		return hasMultiChoice(d.Expression)
	}
	for _, alt := range anyofAlternatives(d.Expression) {
		if hasMultiChoice(alt) {
			return true
		}
	}
	return false
}

// anyofBindingError refuses a host binding without slot and kind for an anyof
// declaration: LeafKit's All policy packs readings into a named slot.
func (g *generator) anyofBindingError(d *f.Declaration, b RuleBinding) error {
	if d.Kind != "anyof" || b.Slot != "" {
		return nil
	}
	return &BindingError{Err: g.fail(d, d.Expression, "anyof declaration %s requires a host rule binding with slot and kind", d.Name)}
}

func walkExecutable(e *f.Expr, fn func(*f.Expr)) {
	if e.Kind == f.Exact {
		if count, err := strconv.Atoi(e.Count); err == nil && count == 0 {
			return
		}
	}
	fn(e)
	for _, child := range e.Children {
		walkExecutable(child, fn)
	}
}

func (g *generator) declarationsReachingAnyof() map[f.Identity]bool {
	reaches := map[f.Identity]bool{}
	for _, d := range g.declarations {
		if d.Kind == "anyof" {
			reaches[d.ID] = true
		}
	}
	if len(reaches) == 0 {
		return reaches
	}
	for changed := true; changed; {
		changed = false
		for _, d := range g.declarations {
			if reaches[d.ID] || !isParserRuleKind(d.Kind) {
				continue
			}
			if exprReachesAnyof(d.Expression, reaches) {
				reaches[d.ID] = true
				changed = true
			}
		}
	}
	return reaches
}

func exprReachesAnyof(e *f.Expr, reaches map[f.Identity]bool) bool {
	found := false
	walkExecutable(e, func(node *f.Expr) {
		if !found && node.Reference != nil && !node.Reference.External && reaches[node.Reference.Identity] {
			found = true
		}
	})
	return found
}

func (g *generator) reachableFromAnyof() map[f.Identity]bool {
	blocked := map[f.Identity]bool{}
	var queue []*f.Declaration
	for _, d := range g.declarations {
		if d.Kind == "anyof" {
			blocked[d.ID] = true
			queue = append(queue, d)
		}
	}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		walkExecutable(d.Expression, func(e *f.Expr) {
			if e.Reference != nil && !e.Reference.External && !blocked[e.Reference.Identity] {
				if dep, ok := g.lookup(e.Reference.Identity); ok {
					blocked[dep.ID] = true
					queue = append(queue, dep)
				}
			}
		})
	}
	return blocked
}

func (g *generator) validateAnyof(selected *f.Declaration) error {
	if selected != nil && selected.Kind == "anyof" {
		err := g.fail(selected, selected.Expression, "anyof declaration %s cannot be the entry rule", selected.Name)
		if g.options.EntryRule != "" {
			return &EntryRuleError{Err: err}
		}
		return err
	}
	reaches := g.declarationsReachingAnyof()
	if len(reaches) == 0 {
		return nil
	}
	for _, d := range g.declarations {
		if !isParserRuleKind(d.Kind) {
			continue
		}
		policy := g.rules[d.ID].ChoicePolicy
		if policy == "" {
			policy = g.options.ChoicePolicy
		}
		if policy != "longest" {
			continue
		}
		var roots []*f.Expr
		if d.Kind == "anyof" {
			roots = anyofAlternatives(d.Expression)
		} else {
			roots = []*f.Expr{d.Expression}
		}
		for _, root := range roots {
			var bad *f.Expr
			walkExecutable(root, func(e *f.Expr) {
				if bad == nil && e.Kind == f.Choice && len(e.Children) > 1 && exprReachesAnyof(e, reaches) {
					bad = e
				}
			})
			if bad != nil {
				return g.fail(d, bad, "longest choice in %s cannot reach anyof declaration", d.Name)
			}
		}
	}
	return nil
}
