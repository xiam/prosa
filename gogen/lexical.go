package gogen

import (
	"strconv"
	"unicode"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	f "github.com/xiam/prosa/fragments"
)

// Construct the same pinned ByteScan combinators that the generated code uses.
// Counts alone cannot predict ByteScan's composed-program limit. Each panic is
// caught at the expression whose constructor fails, before any output is written.
type lexicalBuilder struct {
	g       *generator
	rules   map[f.Identity]scan.Rule
	classes map[f.Identity]core.Class
}

func (b *lexicalBuilder) declaration(d *f.Declaration) (scan.Rule, error) {
	if r, ok := b.rules[d.ID]; ok {
		return r, nil
	}
	r, err := b.rule(d, d.Expression)
	if err == nil {
		b.rules[d.ID] = r
	}
	return r, err
}
func (b *lexicalBuilder) class(d *f.Declaration, e *f.Expr) core.Class {
	switch e.Kind {
	case f.ReferenceExpr:
		id := e.Reference.Identity
		if c, ok := b.classes[id]; ok {
			return c
		}
		dep, _ := b.g.lookup(id)
		c := b.class(dep, dep.Expression)
		b.classes[id] = c
		return c
	case f.Literal, f.Scalar:
		return core.RuneSet(e.Text)
	case f.Range:
		return core.RuneRange([]rune(e.Children[0].Text)[0], []rune(e.Children[1].Text)[0])
	case f.Complement:
		return b.class(d, e.Children[0]).Not()
	case f.Fold:
		c := b.class(d, e.Children[0])
		return func(r rune) bool {
			if c(r) {
				return true
			}
			for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
				if c(next) {
					return true
				}
			}
			return false
		}
	case f.Choice:
		c := b.class(d, e.Children[0])
		for _, child := range e.Children[1:] {
			c = c.Or(b.class(d, child))
		}
		return c
	default:
		return b.class(d, e.Children[0])
	}
}
func emptyLex() scan.Rule {
	return core.Optional(core.Rune(core.Class(func(rune) bool { return false })))
}
func (b *lexicalBuilder) rule(d *f.Declaration, e *f.Expr) (result scan.Rule, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			result = nil
			err = b.g.fail(d, e, "unsupported ByteScan lexical composition: %v", failure)
		}
	}()
	// A zero repeat emits an empty matcher without constructing its operand.
	// The earlier structural pass still checks every reference and count.
	if e.Kind == f.Exact {
		n, _ := strconv.Atoi(e.Count)
		if n == 0 {
			return emptyLex(), nil
		}
	}
	switch e.Kind {
	case f.ReferenceExpr:
		dep, _ := b.g.lookup(e.Reference.Identity)
		if dep.Kind == "class" {
			return core.Rune(b.class(dep, dep.Expression)), nil
		}
		return b.declaration(dep)
	case f.InlineClass:
		return core.Rune(b.class(d, e.Children[0])), nil
	case f.Literal:
		if e.Text == "" {
			return emptyLex(), nil
		}
		return core.Literal(e.Text), nil
	case f.Fold:
		if e.Children[0].Kind == f.Literal {
			if e.Children[0].Text == "" {
				return emptyLex(), nil
			}
			return core.LiteralIgnoreCase(e.Children[0].Text), nil
		}
		return core.Rune(b.class(d, e)), nil
	}
	children := make([]scan.Rule, 0, len(e.Children))
	for _, c := range e.Children {
		r, e2 := b.rule(d, c)
		if e2 != nil {
			return nil, e2
		}
		children = append(children, r)
	}
	switch e.Kind {
	case f.Sequence:
		if len(children) == 1 {
			return children[0], nil
		}
		return core.Sequence(children...), nil
	case f.Choice:
		if len(children) == 1 {
			return children[0], nil
		}
		return core.Choice(children...), nil
	case f.Optional:
		return core.Optional(children[0]), nil
	case f.ZeroOrMore:
		return core.ZeroOrMore(children[0]), nil
	case f.OneOrMore:
		return core.OneOrMore(children[0]), nil
	case f.Exact:
		n, _ := strconv.Atoi(e.Count)
		return core.Repeat(children[0], n, n), nil
	default:
		return children[0], nil
	}
}
