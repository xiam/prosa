package codegenir

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/xiam/leafkit/tree"
	f "github.com/xiam/prosa/fragments"
)

// ValidateChoicePolicy normalizes and validates a choice policy string.
// Empty string normalizes to ChoiceFirst.
func ValidateChoicePolicy(policy ChoicePolicy) (ChoicePolicy, error) {
	switch policy {
	case "", ChoiceFirst:
		return ChoiceFirst, nil
	case ChoiceLongest:
		return ChoiceLongest, nil
	default:
		return "", fmt.Errorf("invalid choice policy %q: expected first or longest", policy)
	}
}

// Fail constructs a source-located *fragments.Diagnostic for declaration d at
// expression e.
func Fail(p *f.Program, d *f.Declaration, e *f.Expr, format string, args ...any) error {
	line := d.Line
	var span tree.Span
	if e != nil {
		span = e.Span
	}
	if p != nil {
		for _, file := range p.Files {
			if file.Path == d.File {
				line = 1
				for i := 0; i < span.Start && i < len(file.Source); i++ {
					if file.Source[i] == '\n' {
						line++
					} else if file.Source[i] == '\r' {
						line++
						if i+1 < len(file.Source) && file.Source[i+1] == '\n' {
							i++
						}
					}
				}
			}
		}
	}
	return &f.Diagnostic{Span: span, Line: line, Message: fmt.Sprintf(format, args...)}
}

// ResolveEntry selects the entry declaration for p and entryRule.
func ResolveEntry(p *f.Program, entryRule string) (*f.Declaration, error) {
	if p == nil {
		return nil, fmt.Errorf("missing resolved selection")
	}
	if entryRule == "" {
		return p.Selected, nil
	}
	var found *f.Declaration
	for _, d := range p.AllDeclarations {
		if d.File == p.Files[0].Path && d.Name == entryRule {
			found = d
		}
	}
	if found == nil {
		return nil, &EntryRuleError{Err: fmt.Errorf("unknown entry rule %q", entryRule)}
	}
	return found, nil
}

// UnwrapGrouping strips single-child grouping, sequence, choice, and body
// wrappers from e.
func UnwrapGrouping(e *f.Expr) *f.Expr {
	for e != nil && len(e.Children) == 1 {
		switch e.Kind {
		case f.Group, f.Sequence, f.Choice, f.ExprKind("body"):
			e = e.Children[0]
		default:
			return e
		}
	}
	return e
}

// AnyofAlternatives returns the top-level alternatives of an anyof declaration.
func AnyofAlternatives(e *f.Expr) []*f.Expr {
	for e.Kind == f.ExprKind("body") && len(e.Children) == 1 {
		e = e.Children[0]
	}
	if e.Kind == f.Choice {
		return e.Children
	}
	return []*f.Expr{e}
}

// HasMultiChoice reports whether e contains a multi-arm Choice outside
// lookahead predicates and exact-zero repetitions.
func HasMultiChoice(e *f.Expr) bool {
	if e == nil {
		return false
	}
	if e.Kind == f.LookaheadPos || e.Kind == f.LookaheadNeg {
		return false
	}
	if e.Kind == f.Exact {
		if n, err := strconv.Atoi(e.Count); err == nil && n == 0 {
			return false
		}
	}
	if e.Kind == f.Choice && len(e.Children) > 1 {
		return true
	}
	for _, c := range e.Children {
		if HasMultiChoice(c) {
			return true
		}
	}
	return false
}

// HasPolicyChoice reports whether d emits a multi-arm First or Longest choice.
// The top-level alternatives of an anyof declaration form a ChoiceAll choice,
// so only choices nested inside those alternatives count.
func HasPolicyChoice(d *f.Declaration) bool {
	if d.Kind != "anyof" {
		return HasMultiChoice(d.Expression)
	}
	for _, alt := range AnyofAlternatives(d.Expression) {
		if HasMultiChoice(alt) {
			return true
		}
	}
	return false
}

// LowerRecursiveLists rewrites supported directly recursive list declarations
// (`list = list "," item | item`) into `base (sep item)*` on a cloned
// *fragments.Program view without mutating p.
func LowerRecursiveLists(p *f.Program, mode Mode) (*f.Program, map[f.Identity]*RecursiveListInfo, error) {
	lists := map[f.Identity]*RecursiveListInfo{}
	for i := range p.ValidationDeclarations {
		d := &p.ValidationDeclarations[i]
		if d.Kind != "node" && d.Kind != "root" {
			continue
		}
		body := UnwrapGrouping(d.Expression)
		if body.Kind != f.Choice {
			continue
		}
		for _, arm := range body.Children {
			parts := listArmParts(arm)
			if isListSelfReference(parts[0], d.ID) {
				list, err := lowerRecursiveList(p, d, body, mode)
				if err != nil {
					return nil, nil, err
				}
				lists[d.ID] = list
				break
			}
		}
	}
	if len(lists) == 0 {
		return p, lists, nil
	}

	program := *p
	program.AllDeclarations = slices.Clone(program.AllDeclarations)
	program.ValidationDeclarations = slices.Clone(program.ValidationDeclarations)
	for i, d := range program.AllDeclarations {
		if list, ok := lists[d.ID]; ok {
			lowered := *d
			lowered.Expression = list.LoweredBody
			program.AllDeclarations[i] = &lowered
			if program.Selected != nil && program.Selected.ID == d.ID {
				program.Selected = &lowered
			}
		}
	}
	for i, d := range program.ValidationDeclarations {
		if list, ok := lists[d.ID]; ok {
			program.ValidationDeclarations[i].Expression = list.LoweredBody
		}
	}
	return &program, lists, nil
}

func isListSelfReference(e *f.Expr, id f.Identity) bool {
	e = UnwrapGrouping(e)
	if e.Kind == f.Capture {
		e = UnwrapGrouping(e.Children[0])
	}
	return e.Reference != nil && !e.Reference.External && e.Reference.Identity == id
}

func listArmParts(arm *f.Expr) []*f.Expr {
	arm = UnwrapGrouping(arm)
	if arm.Kind == f.Sequence {
		return arm.Children
	}
	return []*f.Expr{arm}
}

func listItem(e *f.Expr, self f.Identity) (*f.Expr, string, bool) {
	e = UnwrapGrouping(e)
	field := ""
	if e.Kind == f.Capture {
		field = e.Text
		e = UnwrapGrouping(e.Children[0])
	}
	if e.Kind == f.Literal && e.Text != "" {
		return e, field, true
	}
	r := e.Reference
	return e, field, r != nil && !r.External && r.Identity != self && (r.Kind == "token" || r.Kind == "node" || r.Kind == "anyof")
}

func lowerRecursiveList(p *f.Program, d *f.Declaration, body *f.Expr, mode Mode) (*RecursiveListInfo, error) {
	unsupported := func(at *f.Expr, reason string) (*RecursiveListInfo, error) {
		return nil, Fail(p, d, at, "unsafe zero-progress recursion in %s: unsupported directly recursive list: %s", d.Name, reason)
	}
	if len(body.Children) != 2 {
		return unsupported(body, "expected one recursive arm followed by one base arm")
	}
	tail := listArmParts(body.Children[0])
	if len(tail) != 3 || !isListSelfReference(tail[0], d.ID) {
		return unsupported(body, "expected the recursive arm to be the list, one literal separator, and one item")
	}
	self := UnwrapGrouping(tail[0])
	if self.Kind == f.Capture {
		return unsupported(self, "the recursive list reference must be uncaptured")
	}
	separator := UnwrapGrouping(tail[1])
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
	if mode != ModeStandalone {
		return unsupported(body, "directly recursive lists require standalone Go generation")
	}

	iteration := &f.Expr{Kind: f.Sequence, Span: body.Children[0].Span, Children: tail[1:]}
	repetition := &f.Expr{Kind: f.ZeroOrMore, Span: iteration.Span, Children: []*f.Expr{iteration}}
	lowered := &f.Expr{Kind: f.Sequence, Span: d.Expression.Span, Children: []*f.Expr{base, repetition}}
	return &RecursiveListInfo{
		Base:          base,
		Separator:     separator,
		LoweredBody:   lowered,
		SeparatorText: separator.Text,
		Span:          d.Expression.Span,
	}, nil
}

// Lower lowers a resolved *fragments.Program into a target-neutral *Module.
func Lower(p *f.Program, opts Options) (*Module, error) {
	mode := opts.Mode
	if mode == "" {
		mode = ModeStandalone
	}
	if p == nil || (mode != ModeLexicalOnly && p.Selected == nil) {
		return nil, fmt.Errorf("missing resolved selection")
	}
	if mode == ModeLexicalOnly {
		if opts.EntryRule != "" {
			return nil, fmt.Errorf("lexical-only and entry-rule are mutually exclusive")
		}
		if opts.ChoicePolicy != "" {
			return nil, fmt.Errorf("choice-policy does not apply to lexical-only mode")
		}
		if p.Language != "" {
			return nil, fmt.Errorf("lexical-only requires a metadata-free rootless lexical fragment")
		}
		if len(p.Files) == 0 || len(p.ValidationDeclarations) == 0 {
			return nil, fmt.Errorf("lexical-only fragment has no declarations")
		}
	}
	defaultPolicy, err := ValidateChoicePolicy(opts.ChoicePolicy)
	if err != nil {
		return nil, err
	}
	if opts.Budgets.DefaultLookahead < 0 {
		return nil, fmt.Errorf("default lookahead must be nonnegative")
	}
	if opts.Budgets.UnboundedLookahead && opts.Budgets.DefaultLookahead > 0 {
		return nil, fmt.Errorf("unboundedLookahead and defaultLookahead > 0 are mutually exclusive")
	}
	if opts.Budgets.UnboundedLookahead && defaultPolicy == ChoiceLongest {
		return nil, fmt.Errorf("unboundedLookahead applies only to choicePolicy first")
	}
	if opts.Budgets.DefaultLookahead > 0 && defaultPolicy == ChoiceLongest {
		return nil, fmt.Errorf("defaultLookahead applies only to choicePolicy first")
	}
	selected, err := ResolveEntry(p, opts.EntryRule)
	if err != nil {
		return nil, err
	}

	loweredProg, lists, err := LowerRecursiveLists(p, mode)
	if err != nil {
		return nil, err
	}
	p = loweredProg

	declIndex := make(map[f.Identity]*f.Declaration, len(p.AllDeclarations))
	for _, d := range p.AllDeclarations {
		if _, exists := declIndex[d.ID]; !exists {
			declIndex[d.ID] = d
		}
	}
	if selected != nil {
		if d, ok := declIndex[selected.ID]; ok {
			selected = d
		}
	}
	if err := ValidateListBoundaries(p, selected, lists); err != nil {
		return nil, err
	}

	// Collect reachable declarations and inline parser literals.
	visited := map[f.Identity]bool{}
	literalSet := map[string]bool{}
	var literals []string
	var visit func(*f.Declaration)
	visit = func(d *f.Declaration) {
		if d == nil || visited[d.ID] {
			return
		}
		visited[d.ID] = true
		walkExpr(d.Expression, func(e *f.Expr) {
			if e.Reference != nil && !e.Reference.External {
				visit(declIndex[e.Reference.Identity])
			}
			if SymbolKind(d.Kind).IsParserRule() && e.Kind == f.Literal && !literalSet[e.Text] {
				literalSet[e.Text] = true
				literals = append(literals, e.Text)
			}
		})
	}
	if mode == ModeLexicalOnly && selected == nil {
		for _, d := range p.AllDeclarations {
			if d.File == p.Files[0].Path {
				visit(d)
			}
		}
	} else {
		visit(selected)
	}
	if mode == ModeStandalone {
		if opts.EntryRule == "" && p.Language != "" {
			for _, d := range p.AllDeclarations {
				if d.Active && (d.Kind == "token" || d.Kind == "skip") {
					visit(d)
				}
			}
		} else if selected != nil && SymbolKind(selected.Kind).IsParserRule() {
			for _, d := range p.AllDeclarations {
				if d.Active && d.Kind == "skip" {
					visit(d)
				}
			}
		}
	}

	var reachable []*f.Declaration
	for _, d := range p.AllDeclarations {
		if visited[d.ID] {
			reachable = append(reachable, d)
		}
	}

	// Resolve and validate per-rule choice settings before anyof/lowering checks.
	resolvedChoices := make(map[f.Identity]ChoiceSpec, len(reachable))
	for _, d := range reachable {
		if !SymbolKind(d.Kind).IsParserRule() {
			continue
		}
		rp, hasRP := opts.RulePolicies[d.ID]
		spec, err := resolveRuleChoiceSpec(p, d, defaultPolicy, opts.Budgets, rp, hasRP)
		if err != nil {
			return nil, err
		}
		resolvedChoices[d.ID] = spec
	}

	// Validate anyof entry and longest-reaching-anyof constraints.
	reachesAnyof := declarationsReachingAnyof(reachable)
	fromAnyof := reachableFromAnyof(reachable, declIndex)
	if err := validateAnyof(p, reachable, selected, opts, defaultPolicy, reachesAnyof); err != nil {
		return nil, err
	}

	if mode == ModeLexicalOnly {
		for _, d := range reachable {
			if d.Kind != "class" && d.Kind != "pattern" && d.Kind != "token" {
				return nil, Fail(p, d, d.Expression, "lexical-only mode supports only class, pattern, and token declarations")
			}
		}
	}

	// Compute recursion flags across reachable declarations.
	recursive := computeRecursive(reachable)

	m := &Module{
		Program:        p,
		Mode:           mode,
		ChoicePolicy:   defaultPolicy,
		Budgets:        opts.Budgets,
		Literals:       literals,
		RecursiveLists: lists,
		ruleIndex:      make(map[f.Identity]*Rule),
		symIndex:       make(map[f.Identity]*Symbol),
	}

	for _, d := range reachable {
		sym := Symbol{
			ID:                 d.ID,
			FlatName:           d.FlatName,
			Name:               d.Name,
			Kind:               SymbolKind(d.Kind),
			File:               d.File,
			Line:               d.Line,
			Span:               d.Expression.Span,
			Recursive:          recursive[d.ID],
			ReachesAnyof:       reachesAnyof[d.ID],
			ReachableFromAnyof: fromAnyof[d.ID],
		}
		if sym.Recursive {
			m.HasRecursion = true
		}
		if sym.Kind == SymbolSkip {
			m.HasSkips = true
		}
		if sym.Kind == SymbolAnyof {
			m.HasAnyof = true
		}
		m.Symbols = append(m.Symbols, sym)
	}
	for i := range m.Symbols {
		sym := &m.Symbols[i]
		m.symIndex[sym.ID] = sym
		if selected != nil && sym.ID == selected.ID {
			m.Entry = sym
		}
	}

	for _, d := range reachable {
		sym := *m.symIndex[d.ID]
		if !sym.Kind.IsParserRule() {
			m.Lexical = append(m.Lexical, LexicalRule{Symbol: sym, Decl: d})
			continue
		}
		spec := resolvedChoices[d.ID]
		rule := Rule{
			Symbol:             sym,
			ChoicePolicy:       spec.Policy,
			Lookahead:          spec.Lookahead,
			UnboundedLookahead: spec.UnboundedLookahead,
			RecursiveList:      lists[d.ID],
		}
		switch sym.Kind {
		case SymbolExpr:
			exprRule, err := lowerExprRule(p, d, rule, declIndex)
			if err != nil {
				return nil, err
			}
			rule.Expr = exprRule
		case SymbolAnyof:
			alts := AnyofAlternatives(d.Expression)
			loweredAlts := make([]*Expr, len(alts))
			for i, alt := range alts {
				loweredAlt, err := lowerExpr(p, d, alt, rule, declIndex)
				if err != nil {
					return nil, err
				}
				loweredAlts[i] = loweredAlt
			}
			rule.Anyof = &AnyofRule{
				Alternatives: loweredAlts,
				Span:         d.Expression.Span,
			}
		case SymbolNode, SymbolRoot:
			body, err := lowerExpr(p, d, d.Expression, rule, declIndex)
			if err != nil {
				return nil, err
			}
			rule.Body = body
		}
		m.Rules = append(m.Rules, rule)
	}
	for i := range m.Rules {
		m.ruleIndex[m.Rules[i].Symbol.ID] = &m.Rules[i]
	}
	return m, nil
}

func resolveRuleChoiceSpec(p *f.Program, d *f.Declaration, defaultPolicy ChoicePolicy, budgets Budgets, rp RulePolicy, hasRP bool) (ChoiceSpec, error) {
	if hasRP {
		if rp.Lookahead < 0 {
			return ChoiceSpec{}, Fail(p, d, d.Expression, "lookahead must be nonnegative")
		}
		if _, err := ValidateChoicePolicy(rp.ChoicePolicy); err != nil {
			return ChoiceSpec{}, Fail(p, d, d.Expression, "%s", err)
		}
		if rp.UnboundedLookahead && rp.Lookahead > 0 {
			return ChoiceSpec{}, Fail(p, d, d.Expression, "unboundedLookahead and lookahead > 0 are mutually exclusive")
		}
	}
	effPolicy := rp.ChoicePolicy
	if effPolicy == "" {
		effPolicy = defaultPolicy
	}

	spec := ChoiceSpec{
		Policy: effPolicy,
	}
	switch {
	case hasRP && rp.Lookahead > 0:
		spec.Lookahead = rp.Lookahead
	case hasRP && rp.UnboundedLookahead:
		spec.UnboundedLookahead = true
	case effPolicy == ChoiceFirst:
		if budgets.UnboundedLookahead {
			spec.UnboundedLookahead = true
		} else if budgets.DefaultLookahead > 0 {
			spec.Lookahead = budgets.DefaultLookahead
		}
	}

	if spec.UnboundedLookahead && spec.Lookahead > 0 {
		return ChoiceSpec{}, Fail(p, d, d.Expression, "unboundedLookahead and lookahead > 0 are mutually exclusive")
	}
	if spec.UnboundedLookahead && spec.Policy == ChoiceLongest {
		return ChoiceSpec{}, Fail(p, d, d.Expression, "unboundedLookahead applies only to choicePolicy first")
	}
	if spec.Lookahead > 0 && spec.Policy == ChoiceLongest && HasPolicyChoice(d) {
		return ChoiceSpec{}, Fail(p, d, d.Expression, "lookahead applies only to choicePolicy first")
	}
	return spec, nil
}

func walkExpr(e *f.Expr, fn func(*f.Expr)) {
	if e == nil {
		return
	}
	fn(e)
	for _, c := range e.Children {
		walkExpr(c, fn)
	}
}

func walkExecutable(e *f.Expr, fn func(*f.Expr)) {
	if e == nil {
		return
	}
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

func declarationsReachingAnyof(decls []*f.Declaration) map[f.Identity]bool {
	reaches := map[f.Identity]bool{}
	for _, d := range decls {
		if d.Kind == "anyof" {
			reaches[d.ID] = true
		}
	}
	if len(reaches) == 0 {
		return reaches
	}
	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			if reaches[d.ID] || !SymbolKind(d.Kind).IsParserRule() {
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

func reachableFromAnyof(decls []*f.Declaration, declIndex map[f.Identity]*f.Declaration) map[f.Identity]bool {
	blocked := map[f.Identity]bool{}
	var queue []*f.Declaration
	for _, d := range decls {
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
				if dep, ok := declIndex[e.Reference.Identity]; ok {
					blocked[dep.ID] = true
					queue = append(queue, dep)
				}
			}
		})
	}
	return blocked
}

func validateAnyof(p *f.Program, decls []*f.Declaration, selected *f.Declaration, opts Options, defaultPolicy ChoicePolicy, reaches map[f.Identity]bool) error {
	if selected != nil && selected.Kind == "anyof" {
		err := Fail(p, selected, selected.Expression, "anyof declaration %s cannot be the entry rule", selected.Name)
		if opts.EntryRule != "" {
			return &EntryRuleError{Err: err}
		}
		return err
	}
	if len(reaches) == 0 {
		return nil
	}
	for _, d := range decls {
		if !SymbolKind(d.Kind).IsParserRule() {
			continue
		}
		policy := opts.RulePolicies[d.ID].ChoicePolicy
		if policy == "" {
			policy = defaultPolicy
		}
		if policy != ChoiceLongest {
			continue
		}
		var roots []*f.Expr
		if d.Kind == "anyof" {
			roots = AnyofAlternatives(d.Expression)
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
				return Fail(p, d, bad, "longest choice in %s cannot reach anyof declaration", d.Name)
			}
		}
	}
	return nil
}

func computeRecursive(decls []*f.Declaration) map[f.Identity]bool {
	edges := map[f.Identity][]f.Identity{}
	for _, d := range decls {
		walkExpr(d.Expression, func(e *f.Expr) {
			if r := e.Reference; r != nil && !r.External {
				edges[d.ID] = append(edges[d.ID], r.Identity)
			}
		})
	}
	recursive := map[f.Identity]bool{}
	for _, d := range decls {
		id := d.ID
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
			recursive[id] = true
		}
	}
	return recursive
}

func lowerExprRule(p *f.Program, d *f.Declaration, rule Rule, declIndex map[f.Identity]*f.Declaration) (*ExprRule, error) {
	if len(d.Expression.Children) == 0 || len(d.Expression.Children[0].Children) == 0 {
		return nil, Fail(p, d, d.Expression, "expression atom must consume at least one token")
	}
	atom, err := lowerExpr(p, d, d.Expression.Children[0].Children[0], rule, declIndex)
	if err != nil {
		return nil, err
	}
	ops := make([]ExprOperator, 0, len(d.Expression.Children)-1)
	for _, op := range d.Expression.Children[1:] {
		var form ExprOpForm
		switch op.Kind {
		case f.ExprPrefix:
			form = OpPrefix
		case f.ExprInfix:
			form = OpInfix
		case f.ExprPostfix:
			form = OpPostfix
		default:
			return nil, Fail(p, d, op, "unsupported expr operator %s", op.Kind)
		}
		pow, err := strconv.Atoi(op.Power)
		if err != nil || pow < 0 {
			return nil, Fail(p, d, op, "invalid operator power %q", op.Power)
		}
		opKind := op.OpKind
		if opKind == "" {
			opKind = d.FlatName + ":" + string(form)
		}
		assoc := AssocLeft
		if form == OpInfix {
			switch op.Assoc {
			case "right":
				assoc = AssocRight
			case "nonassoc":
				assoc = AssocNonAssoc
			}
		}
		eo := ExprOperator{
			Form:   form,
			Match:  lowerTokenPredicate(op.Children[0], declIndex),
			Power:  pow,
			Assoc:  assoc,
			OpKind: opKind,
			Span:   op.Span,
		}
		if form == OpPostfix && len(op.Children) > 1 {
			tail, err := lowerExpr(p, d, op.Children[1], rule, declIndex)
			if err != nil {
				return nil, err
			}
			eo.Tail = tail
		}
		ops = append(ops, eo)
	}
	return &ExprRule{
		Atom:      atom,
		Operators: ops,
		Span:      d.Expression.Span,
	}, nil
}

func lowerTokenPredicate(e *f.Expr, declIndex map[f.Identity]*f.Declaration) TokenPredicate {
	switch e.Kind {
	case f.ReferenceExpr:
		r := e.Reference
		ref := &SymbolRef{
			Identity: r.Identity,
			Kind:     SymbolKind(r.Kind),
			External: r.External,
		}
		if !r.External {
			if d, ok := declIndex[r.Identity]; ok {
				ref.FlatName = d.FlatName
			}
		}
		return TokenPredicate{
			Kind: PredicateTokenRef,
			Ref:  ref,
			Span: e.Span,
		}
	case f.Literal:
		return TokenPredicate{
			Kind:    PredicateLiteral,
			Literal: e.Text,
			Span:    e.Span,
		}
	default:
		panic("validated token predicate: " + e.Kind)
	}
}

func lowerLookaheadPredicates(e *f.Expr, declIndex map[f.Identity]*f.Declaration) []TokenPredicate {
	switch e.Kind {
	case f.Group:
		return lowerLookaheadPredicates(e.Children[0], declIndex)
	case f.Choice, f.Sequence:
		var out []TokenPredicate
		for _, c := range e.Children {
			out = append(out, lowerLookaheadPredicates(c, declIndex)...)
		}
		return out
	case f.ReferenceExpr, f.Literal:
		return []TokenPredicate{lowerTokenPredicate(e, declIndex)}
	default:
		panic("validated lookahead operand: " + e.Kind)
	}
}

func lowerExpr(p *f.Program, d *f.Declaration, e *f.Expr, rule Rule, declIndex map[f.Identity]*f.Declaration) (*Expr, error) {
	switch e.Kind {
	case f.Group, f.ExprKind("body"):
		return lowerExpr(p, d, e.Children[0], rule, declIndex)
	case f.LookaheadPos:
		return &Expr{
			Kind:       ExprLookaheadPos,
			Span:       e.Span,
			Source:     e,
			Predicates: lowerLookaheadPredicates(e.Children[0], declIndex),
		}, nil
	case f.LookaheadNeg:
		return &Expr{
			Kind:       ExprLookaheadNeg,
			Span:       e.Span,
			Source:     e,
			Predicates: lowerLookaheadPredicates(e.Children[0], declIndex),
		}, nil
	case f.ReferenceExpr:
		r := e.Reference
		ref := &SymbolRef{
			Identity: r.Identity,
			Kind:     SymbolKind(r.Kind),
			External: r.External,
		}
		if !r.External {
			if dep, ok := declIndex[r.Identity]; ok {
				ref.FlatName = dep.FlatName
			}
		}
		return &Expr{
			Kind:   ExprRef,
			Span:   e.Span,
			Source: e,
			Ref:    ref,
		}, nil
	case f.Literal:
		return &Expr{
			Kind:    ExprLiteral,
			Span:    e.Span,
			Source:  e,
			Literal: e.Text,
		}, nil
	case f.Choice:
		if len(e.Children) == 1 {
			return lowerExpr(p, d, e.Children[0], rule, declIndex)
		}
		children := make([]*Expr, len(e.Children))
		for i, c := range e.Children {
			child, err := lowerExpr(p, d, c, rule, declIndex)
			if err != nil {
				return nil, err
			}
			children[i] = child
		}
		spec := &ChoiceSpec{
			Policy:             rule.ChoicePolicy,
			Lookahead:          rule.Lookahead,
			UnboundedLookahead: rule.UnboundedLookahead,
		}
		return &Expr{
			Kind:     ExprChoice,
			Span:     e.Span,
			Source:   e,
			Choice:   spec,
			Children: children,
		}, nil
	case f.Sequence:
		children := make([]*Expr, len(e.Children))
		for i, c := range e.Children {
			child, err := lowerExpr(p, d, c, rule, declIndex)
			if err != nil {
				return nil, err
			}
			children[i] = child
		}
		return &Expr{
			Kind:     ExprSequence,
			Span:     e.Span,
			Source:   e,
			Children: children,
		}, nil
	case f.Optional:
		child, err := lowerExpr(p, d, e.Children[0], rule, declIndex)
		if err != nil {
			return nil, err
		}
		return &Expr{
			Kind:     ExprOptional,
			Span:     e.Span,
			Source:   e,
			Children: []*Expr{child},
		}, nil
	case f.ZeroOrMore:
		child, err := lowerExpr(p, d, e.Children[0], rule, declIndex)
		if err != nil {
			return nil, err
		}
		return &Expr{
			Kind:     ExprZeroOrMore,
			Span:     e.Span,
			Source:   e,
			Children: []*Expr{child},
		}, nil
	case f.OneOrMore:
		child, err := lowerExpr(p, d, e.Children[0], rule, declIndex)
		if err != nil {
			return nil, err
		}
		return &Expr{
			Kind:     ExprOneOrMore,
			Span:     e.Span,
			Source:   e,
			Children: []*Expr{child},
		}, nil
	case f.Exact:
		n, err := strconv.Atoi(e.Count)
		if err != nil || n < 0 {
			return nil, Fail(p, d, e, "exact repeat count %q is out of supported non-negative int range", e.Count)
		}
		child, err := lowerExpr(p, d, e.Children[0], rule, declIndex)
		if err != nil {
			return nil, err
		}
		return &Expr{
			Kind:     ExprExact,
			Span:     e.Span,
			Source:   e,
			Count:    n,
			Children: []*Expr{child},
		}, nil
	case f.Capture:
		child, err := lowerExpr(p, d, e.Children[0], rule, declIndex)
		if err != nil {
			return nil, err
		}
		return &Expr{
			Kind:        ExprCapture,
			Span:        e.Span,
			Source:      e,
			CaptureName: e.Text,
			Children:    []*Expr{child},
		}, nil
	default:
		panic("validated node operator: " + e.Kind)
	}
}
