package gogen

import (
	"slices"
	"strconv"
	"strings"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	f "github.com/xiam/prosa/fragments"
)

type recursiveList struct {
	base, separator, body *f.Expr
}

// lowerRecursiveLists prepares a private view of the resolved grammar. All
// later checks and emission see the same tree, including its original captures.
func (g *generator) lowerRecursiveLists() (map[f.Identity]recursiveList, error) {
	lists := map[f.Identity]recursiveList{}
	for _, d := range g.p.ValidationDeclarations {
		if d.Kind != "node" && d.Kind != "root" {
			continue
		}
		body := unwrapNodeGrouping(d.Expression)
		if body.Kind != f.Choice {
			continue
		}
		for _, arm := range body.Children {
			parts := listArmParts(arm)
			if isListSelfReference(parts[0], d.ID) {
				list, err := g.lowerRecursiveList(&d, body)
				if err != nil {
					return nil, err
				}
				lists[d.ID] = list
				break
			}
		}
	}

	if len(lists) > 0 {
		program := *g.p
		program.AllDeclarations = slices.Clone(program.AllDeclarations)
		program.ValidationDeclarations = slices.Clone(program.ValidationDeclarations)
		for i, d := range program.AllDeclarations {
			if list, ok := lists[d.ID]; ok {
				lowered := *d
				lowered.Expression = list.body
				program.AllDeclarations[i] = &lowered
			}
		}
		for i, d := range program.ValidationDeclarations {
			if list, ok := lists[d.ID]; ok {
				program.ValidationDeclarations[i].Expression = list.body
			}
		}
		g.p = &program
	}
	return lists, nil
}

func isListSelfReference(e *f.Expr, id f.Identity) bool {
	e = unwrapNodeGrouping(e)
	if e.Kind == f.Capture {
		e = unwrapNodeGrouping(e.Children[0])
	}
	return e.Reference != nil && !e.Reference.External && e.Reference.Identity == id
}

func listArmParts(arm *f.Expr) []*f.Expr {
	arm = unwrapNodeGrouping(arm)
	if arm.Kind == f.Sequence {
		return arm.Children
	}
	return []*f.Expr{arm}
}

func (g *generator) lowerRecursiveList(d *f.Declaration, body *f.Expr) (recursiveList, error) {
	unsupported := func(at *f.Expr, reason string) (recursiveList, error) {
		return recursiveList{}, g.fail(d, at, "unsafe zero-progress recursion in %s: unsupported directly recursive list: %s", d.Name, reason)
	}
	if len(body.Children) != 2 {
		return unsupported(body, "expected one recursive arm followed by one base arm")
	}
	tail := listArmParts(body.Children[0])
	if len(tail) != 3 || !isListSelfReference(tail[0], d.ID) {
		return unsupported(body, "expected the recursive arm to be the list, one literal separator, and one item")
	}
	self := unwrapNodeGrouping(tail[0])
	if self.Kind == f.Capture {
		return unsupported(self, "the recursive list reference must be uncaptured")
	}
	separator := unwrapNodeGrouping(tail[1])
	if separator.Kind != f.Literal || separator.Text == "" {
		return unsupported(separator, "the separator must be an uncaptured nonempty literal")
	}
	base := body.Children[1]
	baseItem, baseField, baseOK := listItem(base, d.ID)
	tailItem, tailField, tailOK := listItem(tail[2], d.ID)
	if !baseOK || !tailOK {
		return unsupported(body, "each arm must have one literal, token, or node item")
	}
	if baseItem.Kind != tailItem.Kind || baseItem.Text != tailItem.Text ||
		(baseItem.Reference != nil && baseItem.Reference.Identity != tailItem.Reference.Identity) {
		return unsupported(tail[2], "both arms must use the same item")
	}
	if baseField != tailField {
		return unsupported(tail[2], "both items must use the same capture field or both be uncaptured")
	}
	if g.options.Bindings != nil || g.options.LexicalOnly {
		return unsupported(body, "directly recursive lists require standalone Go generation")
	}

	iteration := &f.Expr{Kind: f.Sequence, Span: body.Children[0].Span, Children: tail[1:]}
	repetition := &f.Expr{Kind: f.ZeroOrMore, Span: iteration.Span, Children: []*f.Expr{iteration}}
	lowered := &f.Expr{Kind: f.Sequence, Span: d.Expression.Span, Children: []*f.Expr{base, repetition}}
	return recursiveList{base: base, separator: separator, body: lowered}, nil
}

func listItem(e *f.Expr, self f.Identity) (*f.Expr, string, bool) {
	e = unwrapNodeGrouping(e)
	field := ""
	if e.Kind == f.Capture {
		field = e.Text
		e = unwrapNodeGrouping(e.Children[0])
	}
	if e.Kind == f.Literal && e.Text != "" {
		return e, field, true
	}
	r := e.Reference
	return e, field, r != nil && !r.External && r.Identity != self && (r.Kind == "token" || r.Kind == "node" || r.Kind == "anyof")
}

type listBoundaryProof struct {
	separator string
	prefixes  map[*f.Expr]listPrefix
	enabled   []bool
	tokens    map[f.Identity]bool
	lexer     *lexicalBuilder
}

// validateListBoundaries proves that greedy list tails cannot take the first
// token of any continuation reachable from the selected whole-input entry.
func (g *generator) validateListBoundaries(selected *f.Declaration, lists map[f.Identity]recursiveList) error {
	if len(lists) == 0 {
		return nil
	}
	for i := range g.p.ValidationDeclarations {
		d := &g.p.ValidationDeclarations[i]
		if list, ok := lists[d.ID]; ok && g.measure(list.base, "tokens", "").min == 0 {
			return g.fail(d, list.base, "unsupported directly recursive list %s: the base item must consume at least one token", d.Name)
		}
	}
	if selected == nil || !isParserRuleKind(selected.Kind) {
		return nil
	}

	reachable := g.listReachableRules(selected)
	lexer := &lexicalBuilder{g: g, rules: map[f.Identity]scan.Rule{}, classes: map[f.Identity]core.Class{}}
	proved := map[string]bool{}
	for _, d := range reachable {
		list, ok := lists[d.ID]
		if !ok || proved[list.separator.Text] {
			continue
		}
		separator := list.separator.Text
		proof := listBoundaryProof{separator: separator, tokens: map[f.Identity]bool{}, lexer: lexer}
		proof.computePrefixes(reachable)
		if err := proof.checkUses(selected, lists); err != nil {
			return err
		}
		proved[separator] = true
	}
	return nil
}

// listReachableRules keeps the boundary proof within the effective entry's
// reachable parser rules, including productive cycles.
func (g *generator) listReachableRules(entry *f.Declaration) []*f.Declaration {
	reachable := []*f.Declaration{entry}
	seen := map[f.Identity]bool{entry.ID: true}
	for i := 0; i < len(reachable); i++ {
		walkListCalls(reachable[i].Expression, func(id f.Identity) {
			if !seen[id] {
				seen[id] = true
				callee, _ := g.lookup(id)
				reachable = append(reachable, callee)
			}
		})
	}
	return reachable
}

func walkListCalls(e *f.Expr, visit func(f.Identity)) {
	switch e.Kind {
	case f.ReferenceExpr:
		if isParserRuleKind(e.Reference.Kind) {
			visit(e.Reference.Identity)
		}
		return
	case f.LookaheadPos, f.LookaheadNeg:
		return
	case f.Exact:
		count, _ := strconv.Atoi(e.Count)
		if count == 0 {
			return
		}
	}
	for _, child := range e.Children {
		walkListCalls(child, visit)
	}
}

func (p *listBoundaryProof) tokenMatchesSeparator(id f.Identity) bool {
	if matches, ok := p.tokens[id]; ok {
		return matches
	}
	// Each emitted named matcher is context-free over runes. A named
	// token can have exactly the separator spelling only if its matcher
	// accepts that complete string in isolation. Competition with other
	// registered rules can further restrict which token kind wins.
	d, _ := p.lexer.g.lookup(id)
	rule, err := p.lexer.declaration(d)
	matches := true
	if err == nil {
		const candidate scan.TokenType = "candidate"
		s := scan.New(strings.NewReader(p.separator))
		defer s.Release()
		if err := s.AddRule(candidate, rule); err == nil {
			token, err := s.Next()
			matches = err != nil || (token.Type() == candidate && token.Text() == p.separator)
		}
	}
	p.tokens[id] = matches
	return matches
}

func (p *listBoundaryProof) checkUses(entry *f.Declaration, lists map[f.Identity]recursiveList) error {
	// Each reachable rule has at most two states, depending on whether its
	// inherited continuation might take the separator. Whole-input EOF
	// seeds the disjoint state.
	type state struct {
		id       f.Identity
		overlaps bool
	}
	g := p.lexer.g
	seen := map[state]bool{}
	var visit func(*f.Declaration, bool) error
	visit = func(d *f.Declaration, overlaps bool) error {
		key := state{id: d.ID, overlaps: overlaps}
		if seen[key] {
			return nil
		}
		seen[key] = true
		return p.walkUses(d.Expression, overlaps, func(use *f.Expr, next bool) error {
			dep, _ := g.lookup(use.Reference.Identity)
			if list, ok := lists[dep.ID]; ok && list.separator.Text == p.separator && next {
				return g.fail(d, use, "unsupported directly recursive list %s in %s: caller continuation may match separator %q", dep.FlatName, d.FlatName, p.separator)
			}
			return visit(dep, next)
		})
	}
	return visit(entry, false)
}

func (p *listBoundaryProof) walkUses(e *f.Expr, after bool, use func(*f.Expr, bool) error) error {
	switch e.Kind {
	case f.ReferenceExpr:
		if isParserRuleKind(e.Reference.Kind) {
			return use(e, after)
		}
		return nil
	case f.Sequence:
		for i := len(e.Children) - 1; i >= 0; i-- {
			child := e.Children[i]
			if err := p.walkUses(child, after, use); err != nil {
				return err
			}
			head := p.prefixes[child]
			after = p.enabled[head.separator] || (p.enabled[head.empty] && after)
		}
		return nil
	case f.ZeroOrMore, f.OneOrMore, f.Exact:
		if e.Kind == f.Exact {
			count, _ := strconv.Atoi(e.Count)
			switch count {
			case 0:
				return nil
			case 1:
				return p.walkUses(e.Children[0], after, use)
			}
		}
		// The next iteration is a possible continuation of an invocation
		// inside any iteration other than the final one.
		after = after || p.enabled[p.prefixes[e.Children[0]].separator]
	case f.ExprBody:
		after = true
	case f.LookaheadPos, f.LookaheadNeg:
		return nil
	}
	for _, c := range e.Children {
		if err := p.walkUses(c, after, use); err != nil {
			return err
		}
	}
	return nil
}
