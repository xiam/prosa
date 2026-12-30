package codegenir

import (
	"strconv"
	"strings"
	"unicode"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	f "github.com/xiam/prosa/fragments"
)

// ListReachableRules returns the parser rules reachable from entry, including
// productive cycles, for recursive-list boundary validation.
func ListReachableRules(p *f.Program, entry *f.Declaration) []*f.Declaration {
	declIndex := make(map[f.Identity]*f.Declaration, len(p.AllDeclarations))
	for _, d := range p.AllDeclarations {
		if _, exists := declIndex[d.ID]; !exists {
			declIndex[d.ID] = d
		}
	}
	return listReachableRules(declIndex, entry)
}

func listReachableRules(declIndex map[f.Identity]*f.Declaration, entry *f.Declaration) []*f.Declaration {
	reachable := []*f.Declaration{entry}
	seen := map[f.Identity]bool{entry.ID: true}
	for i := 0; i < len(reachable); i++ {
		walkListCalls(reachable[i].Expression, func(id f.Identity) {
			if !seen[id] {
				seen[id] = true
				if callee := declIndex[id]; callee != nil {
					reachable = append(reachable, callee)
				}
			}
		})
	}
	return reachable
}

func walkListCalls(e *f.Expr, visit func(f.Identity)) {
	switch e.Kind {
	case f.ReferenceExpr:
		if SymbolKind(e.Reference.Kind).IsParserRule() {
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

// ValidateListBoundaries proves that directly recursive lists have non-nullable
// base items and that greedy list tails cannot consume the first token of any
// continuation reachable from the selected whole-input entry.
func ValidateListBoundaries(p *f.Program, selected *f.Declaration, lists map[f.Identity]*RecursiveListInfo) error {
	if len(lists) == 0 {
		return nil
	}
	declIndex := make(map[f.Identity]*f.Declaration, len(p.AllDeclarations))
	for _, d := range p.AllDeclarations {
		if _, exists := declIndex[d.ID]; !exists {
			declIndex[d.ID] = d
		}
	}
	for i := range p.ValidationDeclarations {
		d := &p.ValidationDeclarations[i]
		if list, ok := lists[d.ID]; ok && minTokens(declIndex, list.Base) == 0 {
			return Fail(p, d, list.Base, "unsupported directly recursive list %s: the base item must consume at least one token", d.Name)
		}
	}
	if selected == nil || !SymbolKind(selected.Kind).IsParserRule() {
		return nil
	}

	reachable := listReachableRules(declIndex, selected)
	lexer := &listLexicalMatcher{
		declIndex: declIndex,
		rules:     map[f.Identity]scan.Rule{},
		classes:   map[f.Identity]core.Class{},
	}
	proved := map[string]bool{}
	for _, d := range reachable {
		list, ok := lists[d.ID]
		if !ok || proved[list.SeparatorText] {
			continue
		}
		separator := list.SeparatorText
		proof := listBoundaryProof{
			p:         p,
			declIndex: declIndex,
			separator: separator,
			tokens:    map[f.Identity]bool{},
			lexer:     lexer,
		}
		proof.computePrefixes(reachable)
		if err := proof.checkUses(selected, lists); err != nil {
			return err
		}
		proved[separator] = true
	}
	return nil
}

// minTokens computes the minimum number of tokens an expression must consume,
// saturated at 2 (consumers only distinguish 0, 1, and >1).
func minTokens(declIndex map[f.Identity]*f.Declaration, e *f.Expr) int {
	bounds := map[f.Identity]int{}
	var decls []*f.Declaration
	var collect func(*f.Expr)
	collect = func(expr *f.Expr) {
		if r := expr.Reference; r != nil && !r.External && r.Kind != "token" {
			if _, seen := bounds[r.Identity]; !seen {
				bounds[r.Identity] = 0
				if d := declIndex[r.Identity]; d != nil {
					collect(d.Expression)
					decls = append(decls, d)
				}
			}
		}
		for _, child := range expr.Children {
			collect(child)
		}
	}
	collect(e)

	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			v := minTokensExpr(d.Expression, bounds)
			if v > 2 {
				v = 2
			}
			if v != bounds[d.ID] {
				bounds[d.ID] = v
				changed = true
			}
		}
	}

	return minTokensExpr(e, bounds)
}

func minTokensExpr(e *f.Expr, bounds map[f.Identity]int) int {
	if e == nil {
		return 0
	}
	switch e.Kind {
	case f.ReferenceExpr:
		r := e.Reference
		if r.Kind == "token" {
			return 1
		}
		if r.External {
			return 0
		}
		return bounds[r.Identity]
	case f.ExprBody, f.ExprAtom:
		if len(e.Children) == 0 {
			return 0
		}
		return minTokensExpr(e.Children[0], bounds)
	case f.ExprPrefix, f.ExprInfix, f.ExprPostfix, f.LookaheadPos, f.LookaheadNeg:
		return 0
	case f.Literal:
		return 1
	case f.Optional, f.ZeroOrMore:
		return 0
	}
	if len(e.Children) == 0 {
		return 0
	}
	var result int
	for i, c := range e.Children {
		v := minTokensExpr(c, bounds)
		if e.Kind == f.Choice {
			if i == 0 || v < result {
				result = v
			}
		} else {
			result += v
			if result > 2 {
				result = 2
			}
		}
	}
	if e.Kind == f.Exact {
		n, _ := strconv.Atoi(e.Count)
		result *= n
		if result > 2 {
			result = 2
		}
	}
	return result
}

type listBoundaryProof struct {
	p         *f.Program
	declIndex map[f.Identity]*f.Declaration
	separator string
	prefixes  map[*f.Expr]listPrefix
	enabled   []bool
	tokens    map[f.Identity]bool
	lexer     *listLexicalMatcher
}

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

func (p *listBoundaryProof) tokenMatchesSeparator(id f.Identity) bool {
	if matches, ok := p.tokens[id]; ok {
		return matches
	}
	d := p.declIndex[id]
	rule, ok := p.lexer.declaration(d)
	matches := true
	if ok {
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

func (p *listBoundaryProof) checkUses(entry *f.Declaration, lists map[f.Identity]*RecursiveListInfo) error {
	type state struct {
		id       f.Identity
		overlaps bool
	}
	seen := map[state]bool{}
	var visit func(*f.Declaration, bool) error
	visit = func(d *f.Declaration, overlaps bool) error {
		key := state{id: d.ID, overlaps: overlaps}
		if seen[key] {
			return nil
		}
		seen[key] = true
		return p.walkUses(d.Expression, overlaps, func(use *f.Expr, next bool) error {
			dep := p.declIndex[use.Reference.Identity]
			if dep == nil {
				return nil
			}
			if list, ok := lists[dep.ID]; ok && list.SeparatorText == p.separator && next {
				return Fail(p.p, d, use, "unsupported directly recursive list %s in %s: caller continuation may match separator %q", dep.FlatName, d.FlatName, p.separator)
			}
			return visit(dep, next)
		})
	}
	return visit(entry, false)
}

func (p *listBoundaryProof) walkUses(e *f.Expr, after bool, use func(*f.Expr, bool) error) error {
	switch e.Kind {
	case f.ReferenceExpr:
		if SymbolKind(e.Reference.Kind).IsParserRule() {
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

type listLexicalMatcher struct {
	declIndex map[f.Identity]*f.Declaration
	rules     map[f.Identity]scan.Rule
	classes   map[f.Identity]core.Class
}

func (m *listLexicalMatcher) declaration(d *f.Declaration) (scan.Rule, bool) {
	if d == nil {
		return nil, false
	}
	if r, ok := m.rules[d.ID]; ok {
		return r, true
	}
	r, ok := m.rule(d.Expression)
	if ok {
		m.rules[d.ID] = r
	}
	return r, ok
}

func (m *listLexicalMatcher) class(e *f.Expr) core.Class {
	switch e.Kind {
	case f.ReferenceExpr:
		id := e.Reference.Identity
		if c, ok := m.classes[id]; ok {
			return c
		}
		dep := m.declIndex[id]
		c := m.class(dep.Expression)
		m.classes[id] = c
		return c
	case f.Literal, f.Scalar:
		return core.RuneSet(e.Text)
	case f.Range:
		return core.RuneRange([]rune(e.Children[0].Text)[0], []rune(e.Children[1].Text)[0])
	case f.UnicodeClass:
		tbl, ok := f.UnicodeTable(e.Text)
		if !ok {
			panic("unknown Unicode class " + e.Text)
		}
		return core.UnicodeTables(tbl)
	case f.Complement:
		return m.class(e.Children[0]).Not()
	case f.Fold:
		c := m.class(e.Children[0])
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
	case f.ASCIIFold:
		c := m.class(e.Children[0])
		return func(r rune) bool {
			if c(r) {
				return true
			}
			if r >= 'a' && r <= 'z' {
				return c(r - ('a' - 'A'))
			}
			if r >= 'A' && r <= 'Z' {
				return c(r + ('a' - 'A'))
			}
			return false
		}
	case f.Choice:
		c := m.class(e.Children[0])
		for _, child := range e.Children[1:] {
			c = c.Or(m.class(child))
		}
		return c
	default:
		return m.class(e.Children[0])
	}
}

func emptyListLex() scan.Rule {
	return core.Optional(core.Rune(core.Class(func(rune) bool { return false })))
}

func (m *listLexicalMatcher) rule(e *f.Expr) (result scan.Rule, ok bool) {
	defer func() {
		if recover() != nil {
			result = nil
			ok = false
		}
	}()
	if e.Kind == f.Exact {
		n, _ := strconv.Atoi(e.Count)
		if n == 0 {
			return emptyListLex(), true
		}
	}
	switch e.Kind {
	case f.ReferenceExpr:
		dep := m.declIndex[e.Reference.Identity]
		if dep == nil {
			return nil, false
		}
		if dep.Kind == "class" {
			return core.Rune(m.class(dep.Expression)), true
		}
		return m.declaration(dep)
	case f.InlineClass:
		return core.Rune(m.class(e.Children[0])), true
	case f.Literal:
		if e.Text == "" {
			return emptyListLex(), true
		}
		return core.Literal(e.Text), true
	case f.Fold:
		if e.Children[0].Kind == f.Literal {
			if e.Children[0].Text == "" {
				return emptyListLex(), true
			}
			return core.LiteralIgnoreCase(e.Children[0].Text), true
		}
		return core.Rune(m.class(e)), true
	case f.ASCIIFold:
		if e.Children[0].Kind == f.Literal {
			text := e.Children[0].Text
			if text == "" {
				return emptyListLex(), true
			}
			parts := make([]scan.Rule, 0, len(text))
			var lit strings.Builder
			flush := func() {
				if lit.Len() > 0 {
					parts = append(parts, core.Literal(lit.String()))
					lit.Reset()
				}
			}
			for _, r := range text {
				switch {
				case r >= 'a' && r <= 'z':
					flush()
					parts = append(parts, core.Rune(core.RuneSet(string([]rune{r, r - ('a' - 'A')}))))
				case r >= 'A' && r <= 'Z':
					flush()
					parts = append(parts, core.Rune(core.RuneSet(string([]rune{r, r + ('a' - 'A')}))))
				default:
					lit.WriteRune(r)
				}
			}
			flush()
			if len(parts) == 1 {
				return parts[0], true
			}
			return core.Sequence(parts...), true
		}
		return core.Rune(m.class(e)), true
	}
	children := make([]scan.Rule, 0, len(e.Children))
	for _, c := range e.Children {
		r, valid := m.rule(c)
		if !valid {
			return nil, false
		}
		children = append(children, r)
	}
	switch e.Kind {
	case f.Sequence:
		if len(children) == 1 {
			return children[0], true
		}
		return core.Sequence(children...), true
	case f.Choice:
		if len(children) == 1 {
			return children[0], true
		}
		return core.Choice(children...), true
	case f.Optional:
		return core.Optional(children[0]), true
	case f.ZeroOrMore:
		return core.ZeroOrMore(children[0]), true
	case f.OneOrMore:
		return core.OneOrMore(children[0]), true
	case f.Exact:
		n, _ := strconv.Atoi(e.Count)
		return core.Repeat(children[0], n, n), true
	default:
		return children[0], true
	}
}
