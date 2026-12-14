package gogen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	f "github.com/xiam/prosa/fragments"
)

const unbounded = 1000000000

type interval struct{ min, max int }

func add(a, b interval) interval { return interval{capCount(a.min + b.min), capCount(a.max + b.max)} }
func capCount(n int) int {
	if n > unbounded {
		return unbounded
	}
	return n
}
func union(a, b interval) interval {
	if b.min < a.min {
		a.min = b.min
	}
	if b.max > a.max {
		a.max = b.max
	}
	return a
}
func times(a interval, n int) interval {
	multiply := func(v int) int {
		if n == 0 || v == 0 {
			return 0
		}
		if v > unbounded/n {
			return unbounded
		}
		return v * n
	}
	return interval{multiply(a.min), multiply(a.max)}
}

// measure uses traversal-independent declaration bounds. Minima saturate at two:
// consumers only distinguish zero, exactly one, and more than one. Starting
// maxima at unknown keeps recursive upper bounds conservative without expansion.
func (g *generator) measure(e *f.Expr, mode, operand string) interval {
	key := measureKey{e, mode, operand}
	if value, ok := g.measurements[key]; ok {
		return value
	}
	// Constant-operand modes reuse completed declaration proofs. Identity-specific
	// token proofs keep only their scalar result, bounding distinct-token storage.
	var known map[f.Identity]interval
	if operand == "" {
		if g.constantProofs == nil {
			g.constantProofs = map[string]map[f.Identity]interval{}
		}
		known = g.constantProofs[mode]
		if known == nil {
			known = map[f.Identity]interval{}
			g.constantProofs[mode] = known
		}
	}
	bounds := map[f.Identity]interval{}
	var declarations []*f.Declaration
	var collect func(*f.Expr)
	collect = func(expr *f.Expr) {
		if r := expr.Reference; r != nil && !r.External {
			expand := r.Kind != "token"
			if mode == "lex" {
				expand = r.Kind != "class"
			}
			if mode == "children" {
				expand = r.Kind == "expr" || (g.options.Bindings != nil && r.Kind != "token" && g.rules[r.Identity].Slot == "")
			}
			if expand {
				if _, seen := bounds[r.Identity]; !seen {
					if completed, ok := known[r.Identity]; ok {
						bounds[r.Identity] = completed
						return
					}
					bounds[r.Identity] = interval{0, unbounded}
					declaration, _ := g.lookup(r.Identity)
					collect(declaration.Expression)
					declarations = append(declarations, declaration)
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
		for _, d := range declarations {
			value := g.measureExpression(d.Expression, mode, operand, bounds)
			if value.min > 2 {
				value.min = 2
			}
			if value != bounds[d.ID] {
				bounds[d.ID] = value
				changed = true
			}
		}
	}

	if known != nil {
		for _, d := range declarations {
			known[d.ID] = bounds[d.ID]
		}
	}

	value := g.measureExpression(e, mode, operand, bounds)
	if g.measurements == nil {
		g.measurements = map[measureKey]interval{}
	}
	g.measurements[key] = value
	return value
}

func (g *generator) measureExpression(e *f.Expr, mode, operand string, bounds map[f.Identity]interval) interval {
	switch e.Kind {
	case f.ReferenceExpr:
		r := e.Reference
		if mode == "lex" {
			if r.Kind == "class" {
				return interval{1, 1}
			}
			return bounds[r.Identity]
		}
		if mode == "children" {
			if !r.External && r.Kind == "expr" {
				return bounds[r.Identity]
			}
			if !r.External && r.Kind != "token" && g.options.Bindings != nil && g.rules[r.Identity].Slot == "" {
				return bounds[r.Identity]
			}
			return interval{1, 1}
		}
		if r.Kind == "token" {
			if mode == "tokens" || mode == "atomTokens" || g.referenceKey(r) == operand {
				return interval{1, 1}
			}
			return interval{}
		}
		if r.External {
			return interval{0, unbounded}
		}
		return bounds[r.Identity]
	case f.Scalar, f.Range, f.UnicodeClass, f.Complement, f.InlineClass, f.Fold, f.ASCIIFold:
		if mode == "lex" {
			if (e.Kind == f.Fold || e.Kind == f.ASCIIFold) && e.Children[0].Kind == f.Literal {
				return g.measureExpression(e.Children[0], mode, operand, bounds)
			}
			return interval{1, 1}
		}
	case f.ExprBody:
		if len(e.Children) == 0 {
			return interval{}
		}
		if mode == "children" {
			// When no operator reduces, LeafKit forwards the bare atom unchanged;
			// when any operator reduces, p.Expr emits one operator node.
			atom := g.measureExpression(e.Children[0], mode, operand, bounds)
			if len(e.Children) > 1 {
				return union(atom, interval{1, 1})
			}
			return atom
		}
		v := g.measureExpression(e.Children[0], mode, operand, bounds)
		if len(e.Children) > 1 {
			v.max = unbounded
		}
		return v
	case f.ExprAtom:
		if len(e.Children) == 0 {
			return interval{}
		}
		return g.measureExpression(e.Children[0], mode, operand, bounds)
	case f.ExprPrefix, f.ExprInfix, f.ExprPostfix, f.LookaheadPos, f.LookaheadNeg:
		return interval{}
	case f.Literal:
		if mode == "lex" {
			n := len([]rune(e.Text))
			return interval{n, n}
		}
		if mode == "tokens" || mode == "atomTokens" {
			if mode == "atomTokens" && g.options.Bindings != nil && g.options.Bindings.Literals[e.Text] != "" {
				return interval{0, unbounded}
			}
			return interval{1, 1}
		}
		if mode == "children" {
			return interval{1, 1}
		}
		return interval{}
	}
	if len(e.Children) == 0 {
		return interval{}
	}
	var result interval
	for i, c := range e.Children {
		v := g.measureExpression(c, mode, operand, bounds)
		if e.Kind == f.Choice {
			if i == 0 {
				result = v
			} else {
				result = union(result, v)
			}
		} else {
			result = add(result, v)
		}
	}
	switch e.Kind {
	case f.Optional:
		result.min = 0
	case f.ZeroOrMore:
		result.min = 0
		if result.max > 0 {
			result.max = unbounded
		}
	case f.OneOrMore:
		if result.max > 0 {
			result.max = unbounded
		}
	case f.Exact:
		n, _ := strconv.Atoi(e.Count)
		result = times(result, n)
	}
	return result
}
func (g *generator) measureLexAware(e *f.Expr, mode, operand string) interval {
	return g.measure(e, mode, operand)
}

type fieldInfo struct {
	legacyCount    interval
	count          interval
	operands       map[string]bool
	legacyOperands map[string]bool
}

// Capture traversal records legacy structural identities and live contributions
// together. Exact-zero terms disable contributions, not structural inspection.
func (g *generator) captureOperandSets(e *f.Expr) (map[string]bool, map[string]bool) {
	live, written := map[string]bool{}, map[string]bool{}
	var visit func(*f.Expr, bool)
	visit = func(expr *f.Expr, contributes bool) {
		if expr.Kind == f.LookaheadPos || expr.Kind == f.LookaheadNeg {
			return
		}
		if expr.Kind == f.Exact {
			n, _ := strconv.Atoi(expr.Count)
			if n == 0 {
				contributes = false
			}
		}
		key := ""
		if expr.Reference != nil {
			key = g.referenceKey(expr.Reference)
		} else if expr.Kind == f.Literal {
			key = strconv.Quote(expr.Text)
		}
		if key != "" {
			written[key] = true
			if contributes {
				live[key] = true
			}
		}
		for _, child := range expr.Children {
			visit(child, contributes)
		}
	}
	visit(e, true)
	return live, written
}

func (g *generator) captures(e *f.Expr) map[string]fieldInfo {
	result := map[string]fieldInfo{}
	if e.Kind == f.ReferenceExpr {
		return result
	}
	if e.Kind == f.Capture {
		live, written := g.captureOperandSets(e.Children[0])
		result[e.Text] = fieldInfo{count: interval{1, 1}, legacyCount: interval{1, 1}, operands: live, legacyOperands: written}
		return result
	}

	for i, c := range e.Children {
		child := g.captures(c)
		if e.Kind == f.Choice {
			if i == 0 {
				result = child
				continue
			}
			for name, info := range result {
				v := child[name]
				info.count = union(info.count, v.count)
				info.legacyCount = union(info.legacyCount, v.legacyCount)
				for n := range v.operands {
					info.operands[n] = true
				}
				for n := range v.legacyOperands {
					info.legacyOperands[n] = true
				}
				result[name] = info
			}
			for name, info := range child {
				if _, ok := result[name]; !ok {
					info.count.min = 0
					info.legacyCount.min = 0
					result[name] = info
				}
			}
		} else {
			for name, info := range child {
				v, ok := result[name]
				if !ok {
					v.operands = map[string]bool{}
					v.legacyOperands = map[string]bool{}
				}
				v.count = add(v.count, info.count)
				v.legacyCount = add(v.legacyCount, info.legacyCount)
				for n := range info.operands {
					v.operands[n] = true
				}
				for n := range info.legacyOperands {
					v.legacyOperands[n] = true
				}
				result[name] = v
			}
		}
	}
	for name, v := range result {
		switch e.Kind {
		case f.Optional:
			v.count.min = 0
			v.legacyCount.min = 0
		case f.ZeroOrMore:
			v.count.min = 0
			if v.count.max > 0 {
				v.count.max = unbounded
			}
			v.legacyCount.min = 0
			v.legacyCount.max = unbounded
		case f.OneOrMore:
			if v.count.max > 0 {
				v.count.max = unbounded
			}
			v.legacyCount.max = unbounded
		case f.Exact:
			n, _ := strconv.Atoi(e.Count)
			v.count = times(v.count, n)
			v.legacyCount = times(v.legacyCount, n)
			if n == 0 {
				v.operands = map[string]bool{}
			}
		}
		result[name] = v
	}
	return result
}
func (g *generator) referenceKey(r *f.Reference) string {
	if r.External {
		return r.Identity.Name
	}
	d, _ := g.lookup(r.Identity)
	return g.selector(d)
}
func shape(v interval) string {
	if v.max > 1 {
		return "list"
	}
	if v.min == 0 {
		return "optional"
	}
	return "required"
}
func (g *generator) validate() error {
	if err := g.validateRecursion(); err != nil {
		return err
	}
	for i := range g.p.ValidationDeclarations {
		d := &g.p.ValidationDeclarations[i]
		node := isParserRuleKind(d.Kind)
		if g.options.Bindings != nil {
			if !node {
				return g.fail(d, d.Expression, "unsupported lexical declaration in host mode; supply host token operands")
			}
			if _, ok := g.rules[d.ID]; !ok {
				return &BindingError{Err: g.fail(d, d.Expression, "missing host rule binding for %s", g.selector(d))}
			}
		}
		var err error
		walk(d.Expression, func(e *f.Expr) {
			if err != nil {
				return
			}
			if r := e.Reference; r != nil && r.External {
				if g.options.Bindings == nil {
					err = g.fail(d, e, "unbound host operand %s", r.Identity.Name)
					return
				}
				actual, ok := g.options.Bindings.Operands[r.Identity.Name]
				if !ok {
					err = &BindingError{Err: g.fail(d, e, "missing host operand binding %s", r.Identity.Name)}
					return
				}
				if actual.Kind != r.Kind {
					err = &BindingError{Err: g.fail(d, e, "incompatible host operand %s: resolved %s, bound %s", r.Identity.Name, r.Kind, actual.Kind)}
					return
				}
			}
			if e.Kind == f.Exact {
				n, e2 := strconv.Atoi(e.Count)
				if e2 != nil || n > 1000 {
					err = g.fail(d, e, "unsupported exact count: expected 0..1000")
					return
				}
			}
			if e.Kind == f.UnicodeClass && !node {
				if _, ok := f.UnicodeTable(e.Text); !ok {
					err = g.fail(d, e, "unknown Unicode class %q", e.Text)
					return
				}
			}
			if node {
				switch e.Kind {
				case f.ReferenceExpr, f.Literal, f.Choice, f.Sequence, f.Group, f.ExprKind("body"), f.Optional, f.ZeroOrMore, f.OneOrMore, f.Exact, f.Capture, f.LookaheadPos, f.LookaheadNeg:
				case f.ExprBody, f.ExprAtom, f.ExprPrefix, f.ExprInfix, f.ExprPostfix:
					if d.Kind != "expr" {
						err = g.fail(d, e, "unsupported node operator %s", e.Kind)
						return
					}
				default:
					err = g.fail(d, e, "unsupported node operator %s", e.Kind)
					return
				}
				if e.Kind == f.LookaheadPos || e.Kind == f.LookaheadNeg {
					if g.options.Bindings != nil {
						var checkLA func(*f.Expr)
						checkLA = func(op *f.Expr) {
							if err != nil {
								return
							}
							switch op.Kind {
							case f.ReferenceExpr:
								if op.Reference != nil && op.Reference.External {
									actual, ok := g.options.Bindings.Operands[op.Reference.Identity.Name]
									if ok && actual.Kind == "token" && actual.Pattern == "" {
										err = &BindingError{Err: g.fail(d, op, "missing host pattern binding for lookahead operand %s", op.Reference.Identity.Name)}
									}
								}
							case f.Literal:
								if g.options.Bindings.LiteralPatterns[op.Text] == "" && g.options.Bindings.Literals[op.Text] != "" {
									err = &BindingError{Err: g.fail(d, op, "literal %q has a host rule override without a matching literalPatterns binding", op.Text)}
								}
							default:
								for _, ch := range op.Children {
									checkLA(ch)
								}
							}
						}
						checkLA(e.Children[0])
						if err != nil {
							return
						}
					}
				}
				if e.Kind == f.ExprAtom {
					if len(e.Children) == 0 || g.measure(e.Children[0], "atomTokens", "").min == 0 {
						err = g.fail(d, e, "expression atom must consume at least one token")
						return
					}
				}
				if e.Kind == f.ExprPrefix || e.Kind == f.ExprInfix || e.Kind == f.ExprPostfix {
					pow, e2 := strconv.Atoi(e.Power)
					if e2 != nil || pow < 0 {
						err = g.fail(d, e, "invalid operator power %q", e.Power)
						return
					}
					match := e.Children[0]
					if g.options.Bindings != nil {
						if match.Reference != nil && match.Reference.External {
							actual, ok := g.options.Bindings.Operands[match.Reference.Identity.Name]
							if ok && actual.Kind == "token" && actual.Pattern == "" {
								err = &BindingError{Err: g.fail(d, match, "missing host pattern binding for expr operator operand %s", match.Reference.Identity.Name)}
								return
							}
						} else if match.Kind == f.Literal {
							if g.options.Bindings.LiteralPatterns[match.Text] == "" && g.options.Bindings.Literals[match.Text] != "" {
								err = &BindingError{Err: g.fail(d, match, "literal %q has a host rule override without a matching literalPatterns binding", match.Text)}
								return
							}
						}
					}
				}
				if e.Kind == f.Capture {
					if d.Kind == "expr" {
						err = g.fail(d, e, "direct captures are unsupported inside expr declarations; wrap captured fields in a named node rule")
						return
					}
					v := g.measure(e.Children[0], "children", "")
					if v.min != 1 || v.max != 1 {
						err = g.fail(d, e, "capture %s must yield exactly one direct token or node", e.Text)
						return
					}
					walk(e.Children[0], func(c *f.Expr) {
						if c.Kind == f.Capture {
							err = g.fail(d, c, "unsupported nested capture")
						}
					})
				}
				if e.Kind == f.ZeroOrMore || e.Kind == f.OneOrMore {
					if g.measure(e.Children[0], "tokens", "").min == 0 {
						err = g.fail(d, e, "unsupported repetition of a possibly non-consuming operand")
						return
					}
				}
			}
		})
		if err != nil {
			return err
		}
		if (d.Kind == "token" || d.Kind == "skip") && g.measureLexAware(d.Expression, "lex", "").min == 0 {
			return g.fail(d, d.Expression, "%s %s can match empty input", d.Kind, d.Name)
		}
		if g.options.Bindings != nil {
			b := g.rules[d.ID]
			fields := g.captures(d.Expression)
			for name, allowed := range b.FieldOperands {
				if len(allowed) == 0 {
					return &BindingError{Err: g.fail(d, d.Expression, "incompatible capture %s: allowed operand set must be nonempty", name)}
				}
				if _, ok := b.Fields[name]; !ok {
					return &BindingError{Err: g.fail(d, d.Expression, "incompatible capture %s: allowed operands need a declared field", name)}
				}
			}
			if b.Slot == "" && d.Kind != "expr" && len(fields) > 0 {
				return g.fail(d, d.Expression, "unsupported captures in transparent host rule %s; supply slot and kind", d.Name)
			}
			if g.autoBound[d.ID] {
				continue
			}
			names := []string{}
			for n := range fields {
				names = append(names, n)
			}
			for n := range b.Fields {
				if _, ok := fields[n]; !ok {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				v, ok := fields[n]
				expected, bound := b.Fields[n]
				if !ok || !bound {
					return g.fail(d, d.Expression, "incompatible capture %s: grammar and host fields differ", n)
				}
				if expected.Shape != "required" && expected.Shape != "optional" && expected.Shape != "list" {
					return &BindingError{Err: g.fail(d, d.Expression, "invalid capture shape %q", expected.Shape)}
				}
				cardinality := v.count
				if expected.Operand != "" && b.FieldOperands[n] == nil {
					cardinality = v.legacyCount
					v.operands = v.legacyOperands
					fields[n] = v
				}
				if shape(cardinality) != expected.Shape {
					err := g.fail(d, d.Expression, "incompatible capture %s: expected %s, got %s", n, expected.Shape, shape(cardinality))
					if expected.Operand != "" && len(b.FieldOperands[n]) > 0 {
						return &BindingError{
							Err:          err,
							CheckMessage: fmt.Sprintf("rule %s: fields.%s.operand and fieldOperands.%s are mutually exclusive", d.Name, n, n),
						}
					}
					return err
				}
				want, valid := fieldOperandKeys(expected, b.FieldOperands[n], v)
				if !valid || len(v.operands) != len(want) {
					err := g.fail(d, d.Expression, "incompatible capture %s: expected operand %s (allowed set %v)", n, expected.Operand, b.FieldOperands[n])
					if expected.Operand != "" && len(b.FieldOperands[n]) > 0 {
						return &BindingError{
							Err:          err,
							CheckMessage: fmt.Sprintf("rule %s: fields.%s.operand and fieldOperands.%s are mutually exclusive", d.Name, n, n),
						}
					}
					if expected.Operand == "" && len(b.FieldOperands[n]) == 0 {
						return &BindingError{
							Err:          err,
							CheckMessage: fmt.Sprintf("rule %s: field %s requires either fields.%s.operand or fieldOperands.%s", d.Name, n, n, n),
						}
					}
					if expected.Operand == "" && hasDuplicateString(b.FieldOperands[n]) {
						return &BindingError{
							Err:          err,
							CheckMessage: fmt.Sprintf("rule %s: fieldOperands.%s contains duplicate operand", d.Name, n),
						}
					}
					return err
				}
			}
			if err := g.requireDirectCaptures(d, b, fields); err != nil {
				return err
			}
			if b.ExactToken != "" {
				total := g.measure(d.Expression, "tokens", "")
				key, err := g.tokenKey(d, b.ExactToken)
				if err != nil {
					return &BindingError{Err: g.fail(d, d.Expression, "%s", err)}
				}
				v := g.measure(d.Expression, "token", key)
				if total.min != 1 || total.max != 1 || v.min != 1 || v.max != 1 {
					return g.fail(d, d.Expression, "%s must consume exactly one %s token", d.Name, b.ExactToken)
				}
			}
			for _, name := range b.RequiredTokens {
				key, err := g.tokenKey(d, name)
				if err != nil {
					return &BindingError{Err: g.fail(d, d.Expression, "%s", err)}
				}
				if g.measure(d.Expression, "token", key).min < 1 {
					return g.fail(d, d.Expression, "%s must consume %s on every successful branch", d.Name, name)
				}
			}
		}
	}
	if g.options.Bindings == nil {
		builder := lexicalBuilder{g: g, rules: map[f.Identity]scan.Rule{}, classes: map[f.Identity]core.Class{}}
		for i := range g.p.ValidationDeclarations {
			d := &g.p.ValidationDeclarations[i]
			if d.Kind == "pattern" || d.Kind == "token" || d.Kind == "skip" {
				if _, err := builder.declaration(d); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Resolve invariants from the declaration's resolved token references, never
// from unrelated same-named declarations in another module.
func (g *generator) tokenKey(d *f.Declaration, name string) (string, error) {
	if strings.Contains(name, "#") {
		target, err := g.resolveSelector(name)
		if err != nil {
			return "", err
		}
		if target.Kind != "token" {
			return "", fmt.Errorf("token invariant %q requires a token declaration", name)
		}
		return g.selector(target), nil
	}
	candidates := map[string]bool{}
	seen := map[f.Identity]bool{}
	var visit func(*f.Expr)
	visit = func(e *f.Expr) {
		if r := e.Reference; r != nil {
			if r.Kind == "token" && r.Identity.Name == name {
				candidates[g.referenceKey(r)] = true
			}
			if !r.External && !seen[r.Identity] {
				seen[r.Identity] = true
				dep, _ := g.lookup(r.Identity)
				visit(dep.Expression)
			}
		}
		for _, c := range e.Children {
			visit(c)
		}
	}
	visit(d.Expression)
	if len(candidates) > 1 {
		return "", fmt.Errorf("ambiguous token invariant %q; use file.prosa#Name", name)
	}
	for key := range candidates {
		return key, nil
	}
	if o, ok := g.options.Bindings.Operands[name]; ok && o.Kind == "token" {
		return name, nil
	}
	return "", fmt.Errorf("token invariant %q requires a bound token operand", name)
}

func hasDuplicateString(items []string) bool {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if seen[item] {
			return true
		}
		seen[item] = true
	}
	return false
}
