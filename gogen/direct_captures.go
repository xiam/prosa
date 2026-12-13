package gogen

import (
	"strings"

	f "github.com/xiam/prosa/fragments"
)

// fieldOperandKey resolves the field's spelling against its actual captures,
// so an unrelated same-named declaration cannot change the expected identity.
func fieldOperandKey(name string, info fieldInfo) string {
	if info.operands[name] {
		return name
	}
	var found string
	for actual := range info.operands {
		if strings.HasSuffix(actual, "#"+name) {
			if found != "" {
				return name
			}
			found = actual
		}
	}
	if found != "" {
		return found
	}
	return name
}

// fieldOperandKeys preserves the legacy spelling while allowing an exact set.
func fieldOperandKeys(field Field, allowed []string, info fieldInfo) (map[string]bool, bool) {
	names := allowed
	if field.Operand != "" {
		if len(names) > 0 {
			return nil, false
		}
		names = []string{field.Operand}
	}
	result := map[string]bool{}
	for _, name := range names {
		key := fieldOperandKey(name, info)
		if !info.operands[key] || result[key] {
			return nil, false
		}
		result[key] = true
	}
	return result, len(result) > 0
}

// directOperandKey resolves only references written in this rule. Named rule
// bodies have their own contract; crossing a reference is not a direct capture.
func (g *generator) directOperandKey(d *f.Declaration, name string) (string, error) {
	candidates := map[string]bool{}
	walk(d.Expression, func(e *f.Expr) {
		if r := e.Reference; r != nil {
			key := g.referenceKey(r)
			if key == name || !strings.Contains(name, "#") && r.Identity.Name == name {
				candidates[key] = true
			}
		}
	})
	if len(candidates) == 0 {
		return "", &BindingError{Err: g.fail(d, d.Expression, "direct-capture operand %q is not referenced in rule %s", name, d.Name)}
	}
	if len(candidates) > 1 {
		return "", &BindingError{Err: g.fail(d, d.Expression, "ambiguous direct-capture operand %q; use file.prosa#Name", name)}
	}
	for key := range candidates {
		return key, nil
	}
	panic("nonempty operand candidates")
}

func (g *generator) requireDirectCaptures(d *f.Declaration, b RuleBinding, fields map[string]fieldInfo) error {
	if len(b.RequireDirectCaptures) == 0 {
		return nil
	}
	required := map[string]string{}
	for _, name := range b.RequireDirectCaptures {
		key, err := g.directOperandKey(d, name)
		if err != nil {
			return err
		}
		required[key] = name
	}
	// Field validation already established the resolved operand set and declared
	// shape for each field. Several fields may legitimately share operands.
	matching := map[string]map[string]bool{}
	for name, field := range b.Fields {
		matching[name], _ = fieldOperandKeys(field, b.FieldOperands[name], fields[name])
	}
	var visit func(*f.Expr, map[string]bool) error
	visit = func(e *f.Expr, captured map[string]bool) error {
		if e.Kind == f.LookaheadPos || e.Kind == f.LookaheadNeg {
			return nil
		}
		if r := e.Reference; r != nil {
			key := g.referenceKey(r)
			if name, needed := required[key]; needed && !captured[key] {
				return g.fail(d, e, "operand %s must be directly captured by a matching declared field in %s", name, d.Name)
			}
			return nil
		}
		if e.Kind == f.Capture {
			captured = matching[e.Text]
		}
		for _, child := range e.Children {
			if err := visit(child, captured); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(d.Expression, nil)
}
