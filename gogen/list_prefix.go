package gogen

import (
	"strconv"

	f "github.com/xiam/prosa/fragments"
)

// listPrefix records two possible events for an expression: empty success,
// and a first token take that matches the current list's separator.
type listPrefix struct {
	empty, separator listFact
}

type listFact int

const (
	listFalse listFact = iota
	listTrue
)

// listFacts represents positive Boolean equations as gates. A gate turns
// true after enough of its inputs turn true. Every fact turns true at most
// once, so propagation visits each dependency at most once, even in cycles.
type listFacts struct {
	missing []int
	outputs [][]listFact
}

func (g *listFacts) fact(required int) listFact {
	id := listFact(len(g.missing))
	g.missing = append(g.missing, required)
	g.outputs = append(g.outputs, nil)
	return id
}

func (g *listFacts) connect(input, output listFact) {
	if input != listFalse {
		g.outputs[input] = append(g.outputs[input], output)
	}
}

func (g *listFacts) and(a, b listFact) listFact {
	switch {
	case a == listFalse || b == listFalse:
		return listFalse
	case a == listTrue || a == b:
		return b
	case b == listTrue:
		return a
	}
	out := g.fact(2)
	g.connect(a, out)
	g.connect(b, out)
	return out
}

func (g *listFacts) or(a, b listFact) listFact {
	switch {
	case a == listTrue || b == listTrue:
		return listTrue
	case a == listFalse || a == b:
		return b
	case b == listFalse:
		return a
	}
	out := g.fact(1)
	g.connect(a, out)
	g.connect(b, out)
	return out
}

func (g *listFacts) solve() []bool {
	enabled := make([]bool, len(g.missing))
	pending := []listFact{listTrue}
	enabled[listTrue] = true
	for i := 0; i < len(pending); i++ {
		for _, next := range g.outputs[pending[i]] {
			if enabled[next] {
				continue
			}
			g.missing[next]--
			if g.missing[next] == 0 {
				enabled[next] = true
				pending = append(pending, next)
			}
		}
	}
	return enabled
}

type listPrefixBuilder struct {
	proof *listBoundaryProof
	facts listFacts
	rules map[f.Identity]listPrefix
}

func (p *listBoundaryProof) computePrefixes(rules []*f.Declaration) {
	p.prefixes = map[*f.Expr]listPrefix{}
	builder := listPrefixBuilder{proof: p, rules: map[f.Identity]listPrefix{}}
	builder.facts.fact(1) // listFalse has no enabling inputs.
	builder.facts.fact(0) // listTrue is initially true.
	for _, d := range rules {
		builder.rules[d.ID] = listPrefix{builder.facts.fact(1), builder.facts.fact(1)}
	}
	for _, d := range rules {
		head := builder.first(d.Expression)
		bound := builder.rules[d.ID]
		builder.facts.connect(head.empty, bound.empty)
		builder.facts.connect(head.separator, bound.separator)
	}
	p.enabled = builder.facts.solve()
}

func (b *listPrefixBuilder) first(e *f.Expr) listPrefix {
	if head, ok := b.proof.prefixes[e]; ok {
		return head
	}
	head := b.expressionPrefix(e)
	b.proof.prefixes[e] = head
	return head
}

func (b *listPrefixBuilder) expressionPrefix(e *f.Expr) listPrefix {
	g := &b.facts
	switch e.Kind {
	case f.ReferenceExpr:
		r := e.Reference
		if r.Kind != "token" {
			return b.rules[r.Identity]
		}
		if b.proof.tokenMatchesSeparator(r.Identity) {
			return listPrefix{separator: listTrue}
		}
		return listPrefix{}
	case f.Literal:
		if e.Text == b.proof.separator {
			return listPrefix{separator: listTrue}
		}
		return listPrefix{}
	case f.Sequence:
		prefix := listPrefix{empty: listTrue}
		for _, c := range e.Children {
			next := b.first(c)
			prefix.separator = g.or(prefix.separator, g.and(prefix.empty, next.separator))
			prefix.empty = g.and(prefix.empty, next.empty)
		}
		return prefix
	case f.Choice:
		var prefix listPrefix
		for _, c := range e.Children {
			next := b.first(c)
			prefix.separator = g.or(prefix.separator, next.separator)
			prefix.empty = g.or(prefix.empty, next.empty)
		}
		return prefix
	case f.Group, f.Capture, f.ExprKind("body"), f.OneOrMore:
		return b.first(e.Children[0])
	case f.Optional, f.ZeroOrMore:
		return listPrefix{empty: listTrue, separator: b.first(e.Children[0]).separator}
	case f.Exact:
		count, _ := strconv.Atoi(e.Count)
		if count > 0 {
			return b.first(e.Children[0])
		}
		return listPrefix{empty: listTrue}
	case f.LookaheadPos, f.LookaheadNeg:
		return listPrefix{empty: listTrue}
	default:
		// An expr body has implicit operator parsing. Its own prefix is
		// unknown, but its explicit operands and tails may contain calls.
		for _, c := range e.Children {
			b.first(c)
		}
		return listPrefix{empty: listTrue, separator: listTrue}
	}
}
