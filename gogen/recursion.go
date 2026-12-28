package gogen

import (
	"go/ast"
	"go/parser"
	"strconv"

	f "github.com/xiam/prosa/fragments"
)

// hostRuleProvesTokenTake reports whether a host Go rule expression is a direct
// single-token take call `p.Tok(<expr>)` on the generated LeafKit parser alias.
// Arbitrary Go expressions (such as `p.Opt(...)` or helper calls) do not prove
// recursion progress even when paired with a token Pattern.
func hostRuleProvesTokenTake(ruleExpr string) bool {
	expr, err := parser.ParseExpr(ruleExpr)
	if err != nil {
		return false
	}
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = paren.X
	}
	callExpr, ok := expr.(*ast.CallExpr)
	if !ok || len(callExpr.Args) != 1 || callExpr.Ellipsis.IsValid() {
		return false
	}
	sel, ok := callExpr.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil || sel.Sel.Name != "Tok" {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == "p"
}

func isParserRuleKind(kind string) bool {
	return kind == "node" || kind == "anyof" || kind == "root" || kind == "expr"
}

// validateRecursion separates construction cycles from zero-progress cycles.
// Its finite graph and monotone progress proof never expand recursive bodies.
func (g *generator) validateRecursion() error {
	declarations := map[f.Identity]*f.Declaration{}
	for i := range g.p.ValidationDeclarations {
		d := &g.p.ValidationDeclarations[i]
		declarations[d.ID] = d
	}
	edges := map[f.Identity][]f.Identity{}
	for id, d := range declarations {
		walk(d.Expression, func(e *f.Expr) {
			if r := e.Reference; r != nil && !r.External {
				edges[id] = append(edges[id], r.Identity)
			}
		})
	}
	g.recursive = map[f.Identity]bool{}
	for id := range declarations {
		seen := map[f.Identity]bool{}
		var reaches func(f.Identity) bool
		reaches = func(at f.Identity) bool {
			for _, next := range edges[at] {
				if next == id {
					return true
				}
				if !seen[next] {
					seen[next] = true
					if reaches(next) {
						return true
					}
				}
			}
			return false
		}
		if reaches(id) {
			g.recursive[id] = true
		}
	}
	for i := range g.p.ValidationDeclarations {
		d := &g.p.ValidationDeclarations[i]
		if !g.recursive[d.ID] {
			continue
		}
		if !isParserRuleKind(d.Kind) {
			return g.fail(d, d.Expression, "unsupported recursive lexical declaration %s", d.Name)
		}
		if g.options.Bindings != nil {
			if g.p.Language != "" || d.Kind == "root" {
				return g.fail(d, d.Expression, "unsupported recursive declaration %s: recursion requires rootless Go host node rules", d.Name)
			}
			b := g.rules[d.ID]
			if len(b.Parameters) != 0 || len(b.Arguments) != 0 {
				return &BindingError{Err: g.fail(d, d.Expression, "unsupported recursive parameters or arguments in %s", d.Name)}
			}
		}
	}
	progress := map[f.Identity]bool{}
	if g.options.Bindings == nil {
		for id, d := range declarations {
			if d.Kind == "token" && g.measureLexAware(d.Expression, "lex", "").min > 0 {
				progress[id] = true
			}
		}
	}
	var consumes func(*f.Expr) bool
	consumes = func(e *f.Expr) bool {
		if r := e.Reference; r != nil {
			if r.External {
				if g.options.Bindings != nil {
					if op, ok := g.options.Bindings.Operands[r.Identity.Name]; ok && op.Kind == "token" && op.Pattern != "" && hostRuleProvesTokenTake(op.Rule) {
						return true
					}
				}
				return false
			}
			return progress[r.Identity]
		}
		switch e.Kind {
		case f.ExprBody, f.ExprAtom:
			return len(e.Children) > 0 && consumes(e.Children[0])
		case f.ExprPrefix, f.ExprInfix, f.ExprPostfix, f.LookaheadPos, f.LookaheadNeg:
			return false
		case f.Literal:
			return g.options.Bindings == nil || g.options.Bindings.Literals[e.Text] == ""
		case f.Optional, f.ZeroOrMore:
			return false
		case f.Exact:
			n, _ := strconv.Atoi(e.Count)
			if n == 0 {
				return false
			}
		}
		if e.Kind == f.Choice {
			if len(e.Children) == 0 {
				return false
			}
			for _, c := range e.Children {
				if !consumes(c) {
					return false
				}
			}
			return true
		}
		for _, c := range e.Children {
			if consumes(c) {
				return true
			}
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		for id, d := range declarations {
			if !isParserRuleKind(d.Kind) {
				continue
			}
			if !progress[id] && consumes(d.Expression) {
				progress[id] = true
				changed = true
			}
		}
	}
	zero := map[f.Identity][]f.Identity{}
	var prefix func(f.Identity, *f.Expr)
	prefix = func(id f.Identity, e *f.Expr) {
		if e.Kind == f.ExprBody {
			if len(e.Children) > 0 {
				prefix(id, e.Children[0])
			}
			return
		}
		if e.Kind == f.ExprAtom {
			if len(e.Children) > 0 {
				prefix(id, e.Children[0])
			}
			return
		}
		if e.Kind == f.LookaheadPos || e.Kind == f.LookaheadNeg {
			return
		}
		if e.Kind == f.Exact {
			n, _ := strconv.Atoi(e.Count)
			if n == 0 {
				return
			}
		}
		if r := e.Reference; r != nil {
			if !r.External {
				zero[id] = append(zero[id], r.Identity)
			}
			return
		}
		for _, c := range e.Children {
			prefix(id, c)
			if e.Kind != f.Choice && consumes(c) {
				break
			}
		}
	}
	for id, d := range declarations {
		if !isParserRuleKind(d.Kind) {
			continue
		}
		prefix(id, d.Expression)
	}
	state := map[f.Identity]int{}
	var check func(f.Identity) error
	check = func(id f.Identity) error {
		if state[id] == 2 {
			return nil
		}
		if state[id] == 1 {
			d := declarations[id]
			return g.fail(d, d.Expression, "unsafe zero-progress recursive declaration %s", d.Name)
		}
		state[id] = 1
		for _, next := range zero[id] {
			if err := check(next); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for i := range g.p.ValidationDeclarations {
		if err := check(g.p.ValidationDeclarations[i].ID); err != nil {
			return err
		}
	}
	return nil
}
