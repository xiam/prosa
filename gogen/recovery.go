package gogen

import (
	"fmt"

	f "github.com/xiam/prosa/fragments"
)

type recoveryProduction struct {
	Production, Rule, Body string
	Fields                 []string
}

// recoveryProductions emits variants only for sites whose required capture
// can be replaced without losing a production's consuming prefix.
func (g *generator) recoveryProductions() []recoveryProduction {
	blocked := g.reachableFromAnyof()
	var productions []recoveryProduction
	for _, d := range g.declarations {
		if (d.Kind != "node" && d.Kind != "root") || blocked[d.ID] {
			continue
		}
		body := unwrapNodeGrouping(d.Expression)
		if body.Kind != f.Sequence {
			continue
		}
		counts := map[string]int{}
		walk(body, func(e *f.Expr) {
			if e.Kind == f.Capture {
				counts[e.Text]++
			}
		})
		production := recoveryProduction{Production: d.FlatName, Rule: g.names[d.ID]}
		sites := map[*f.Expr]bool{}
		consumed := false
		for _, part := range body.Children {
			capture := unwrapNodeGrouping(part)
			if consumed && capture.Kind == f.Capture && counts[capture.Text] == 1 {
				operand := unwrapNodeGrouping(capture.Children[0])
				if operand.Kind == f.Literal ||
					(operand.Reference != nil && operand.Reference.Kind == "token") {
					sites[capture] = true
					production.Fields = append(production.Fields, capture.Text)
				}
			}
			consumed = consumed || g.measure(part, "tokens", "").min > 0
		}
		if len(sites) > 0 {
			production.Body = fmt.Sprintf("p.Make(%q, tree.Kind(%q), %s)", d.FlatName, d.FlatName,
				g.nodeWithRecovery(d.Expression, g.rules[d.ID], sites))
			productions = append(productions, production)
		}
	}
	return productions
}

func unwrapNodeGrouping(e *f.Expr) *f.Expr {
	for len(e.Children) == 1 {
		switch e.Kind {
		case f.Group, f.Sequence, f.Choice, f.ExprKind("body"):
			e = e.Children[0]
		default:
			return e
		}
	}
	return e
}
