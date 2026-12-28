package fragments

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/xiam/leafkit/tree"
)

// ExprKind describes an expression without parsing flattened source again.
type ExprKind string

const (
	Literal       ExprKind = "literal"
	Scalar        ExprKind = "scalar"
	Range         ExprKind = "range"
	UnicodeClass  ExprKind = "unicode-class"
	ReferenceExpr ExprKind = "reference"
	Choice        ExprKind = "choice"
	Sequence      ExprKind = "sequence"
	Group         ExprKind = "group"
	InlineClass   ExprKind = "inline-class"
	Complement    ExprKind = "complement"
	Fold          ExprKind = "fold"
	ASCIIFold     ExprKind = "ascii-fold"
	Optional      ExprKind = "optional"
	ZeroOrMore    ExprKind = "zero-or-more"
	OneOrMore     ExprKind = "one-or-more"
	Exact         ExprKind = "exact"
	Capture       ExprKind = "capture"
	ExprBody      ExprKind = "expr-body"
	ExprAtom      ExprKind = "expr-atom"
	ExprPrefix    ExprKind = "expr-prefix"
	ExprInfix     ExprKind = "expr-infix"
	ExprPostfix   ExprKind = "expr-postfix"
	LookaheadPos  ExprKind = "lookahead-pos"
	LookaheadNeg  ExprKind = "lookahead-neg"
)

// Identity is stable within and across compilations of a canonical file.
type Identity struct{ File, Name string }

// Reference identifies either a resolved declaration or a typed host operand.
type Reference struct {
	Identity Identity
	Kind     string
	External bool
	Span     tree.Span
}

// Expr is the typed, source-resolved generator input. Text is decoded for
// literals/scalars, the capture name for Capture, the Unicode class name for
// UnicodeClass, and empty for other operators.
// Exact.Count preserves unsigned decimal source digits; Children preserve order.
type Expr struct {
	Kind      ExprKind
	Span      tree.Span
	Text      string
	Count     string
	Power     string
	Assoc     string
	OpKind    string
	Reference *Reference
	Children  []*Expr
}

func convert(n *Syntax, m *module, d *decl, external map[string]string) (*Expr, error) {
	return convertIn(n, m, d, external, d.Kind == "class", false)
}

func convertIn(n *Syntax, m *module, d *decl, external map[string]string, inClass bool, inOpMatch bool) (*Expr, error) {
	kind := string(n.Info().Kind)
	fail := func(format string, args ...any) (*Expr, error) {
		return nil, syntaxError(m.path, m.definition.Source, n.Span().Start, format, args...)
	}
	e := &Expr{Kind: ExprKind(kind), Span: n.Span()}
	switch kind {
	case "term":
		base, err := convertIn(n.Children[0], m, d, external, inClass, false)
		if err != nil {
			return nil, err
		}
		if len(n.Children) == 1 {
			return base, nil
		}
		if base.Kind == LookaheadPos || base.Kind == LookaheadNeg {
			return fail("lookahead predicate cannot take a quantifier or capture")
		}
		suffix := n.Children[1]
		e = &Expr{Kind: ExprKind(suffix.Info().Kind), Span: n.Span(), Children: []*Expr{base}}
		switch e.Kind {
		case Capture:
			e.Text = suffix.Tokens[1].Text
		case Exact:
			e.Count = suffix.Tokens[1].Text
		}
		return e, nil
	case "lookahead-pos", "lookahead-neg":
		operand, err := convertIn(n.Children[0], m, d, external, false, false)
		if err != nil {
			return nil, err
		}
		if err := validateLookaheadOperand(operand, m); err != nil {
			return nil, err
		}
		e.Children = []*Expr{operand}
		return e, nil
	case "expr-prefix", "expr-infix", "expr-postfix":
		if kind == "expr-infix" {
			e.Assoc = n.Tokens[1].Text
			e.Power = n.Tokens[2].Text
		} else {
			e.Power = n.Tokens[1].Text
		}
		match, err := convertIn(n.Children[0], m, d, external, false, true)
		if err != nil {
			return nil, err
		}
		e.Children = append(e.Children, match)
		for _, c := range n.Children[1:] {
			ck := string(c.Info().Kind)
			switch ck {
			case "op-kind":
				e.OpKind = c.Tokens[1].Text
			case "op-tail":
				tail, err := convertIn(c.Children[0], m, d, external, false, false)
				if err != nil {
					return nil, err
				}
				e.Children = append(e.Children, tail)
			}
		}
		return e, nil
	case "reference":
		ts := n.tokens()
		target := m
		name := ts[0].Text
		k := external[name]
		isExternal := true
		if len(ts) > 1 {
			target = m.aliases[name]
			if target == nil {
				return fail("unknown namespace %s", name)
			}
			name = ts[2].Text
			k = ""
		}
		found := target.names[name]
		id := Identity{Name: name}
		if found != nil {
			k = found.Kind
			isExternal = false
			id = found.ID
		}
		kinds := "class pattern"
		if d.Kind == "node" || d.Kind == "anyof" || d.Kind == "root" {
			kinds = "token node anyof expr root"
		} else if d.Kind == "expr" {
			kinds = "token node expr root"
		}
		if inOpMatch {
			kinds = "token"
		}
		if d.classReference {
			kinds = "class"
		}
		if k == "" || !slices.Contains(strings.Fields(kinds), k) {
			return fail("expected %s reference, got %s (%s)", kinds, name, k)
		}
		e.Reference = &Reference{Identity: id, Kind: k, External: isExternal, Span: e.Span}
		if found != nil {
			d.deps = append(d.deps, found)
			d.edits = append(d.edits, edit{e.Span.Start, e.Span.End, found.FlatName})
		}
		return e, nil
	case "class-reference":
		previous := d.classReference
		d.classReference = true
		result, err := convertIn(n.Children[0], m, d, external, inClass, false)
		d.classReference = previous
		if result != nil {
			result.Span = e.Span
		}
		return result, err
	case "unicode-class":
		raw := n.Tokens[0].Text
		name := raw[3 : len(raw)-1]
		if _, ok := UnicodeTable(name); !ok {
			return fail("unknown Unicode class %q", name)
		}
		e.Text = name
		return e, nil
	case "literal", "scalar":
		t := n.Tokens[0]
		e.Text = t.Text
		if t.Kind == "string" {
			e.Text = decoded(t)
		}
		if kind == "scalar" {
			if utf8.RuneCountInString(e.Text) != 1 || t.Kind != "string" && (len(e.Text) != 1 || !identifierPart(rune(e.Text[0])) || e.Text == "_") {
				return fail("expected one scalar in %q", t.Text)
			}
		} else if (d.Kind == "node" || d.Kind == "anyof" || d.Kind == "root" || d.Kind == "expr") && e.Text == "" {
			return fail("empty node literal")
		}
		return e, nil
	}
	for _, c := range n.Children {
		v, err := convertIn(c, m, d, external, inClass || kind == "inline-class", false)
		if err != nil {
			return nil, err
		}
		e.Children = append(e.Children, v)
	}
	if (kind == "fold" || kind == "ascii-fold") && inClass && e.Children[0].Kind == Literal && utf8.RuneCountInString(e.Children[0].Text) != 1 {
		return fail("expected one scalar in folded class literal")
	}
	if kind == "range" {
		if len(e.Children) == 1 {
			return e.Children[0], nil
		}
		a, _ := utf8.DecodeRuneInString(e.Children[0].Text)
		b, _ := utf8.DecodeRuneInString(e.Children[1].Text)
		if b < a {
			return fail("descending range")
		}
	}
	return e, nil
}

// validateLookaheadOperand ensures a lookahead predicate matches only a single
// token reference, a non-empty quoted literal, or a parenthesized alternation
// of single tokens and non-empty quoted literals.
func validateLookaheadOperand(e *Expr, m *module) error {
	switch e.Kind {
	case Literal:
		if e.Text == "" {
			return syntaxError(m.path, m.definition.Source, e.Span.Start, "empty literal in lookahead predicate")
		}
		return nil
	case ReferenceExpr:
		if e.Reference == nil || e.Reference.Kind != "token" {
			got := ""
			if e.Reference != nil {
				got = e.Reference.Kind
			}
			return syntaxError(m.path, m.definition.Source, e.Span.Start, "lookahead operand must be a token or literal, got %s", got)
		}
		return nil
	case Group:
		if len(e.Children) != 1 {
			return syntaxError(m.path, m.definition.Source, e.Span.Start, "invalid lookahead group")
		}
		return validateLookaheadOperand(e.Children[0], m)
	case Choice:
		if len(e.Children) == 0 {
			return syntaxError(m.path, m.definition.Source, e.Span.Start, "empty lookahead choice")
		}
		for _, c := range e.Children {
			if err := validateLookaheadOperand(c, m); err != nil {
				return err
			}
		}
		return nil
	case Sequence:
		if len(e.Children) == 1 {
			return validateLookaheadOperand(e.Children[0], m)
		}
		return syntaxError(m.path, m.definition.Source, e.Span.Start, "multi-token sequence is unsupported in single-token lookahead predicate")
	default:
		return syntaxError(m.path, m.definition.Source, e.Span.Start, "unsupported %s in single-token lookahead predicate", e.Kind)
	}
}

type edit struct {
	start, end  int
	replacement string
}

func lower(source string, start, end int, edits []edit) string {
	var out strings.Builder
	at := start
	for _, e := range edits {
		out.WriteString(source[at:e.start])
		out.WriteString(e.replacement)
		at = e.end
	}
	out.WriteString(source[at:end])
	// Remove physical-line comments before joining a braced body. Token source
	// locations and the typed expression always refer to the original file.
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(out.String(), "\r\n", "\n"), "\r", "\n"), "\n")
	for i, line := range lines {
		lines[i] = stripComment(line)
	}
	return strings.TrimSpace(strings.Join(lines, " "))
}

// stripComment runs only after ByteScan has validated physical-line strings.
func stripComment(s string) string {
	quote := false
	for i := 0; i < len(s); i++ {
		if quote {
			if s[i] == '\\' {
				i++
			} else if s[i] == '"' {
				quote = false
			}
			continue
		}
		if s[i] == '"' {
			quote = true
		} else if strings.HasPrefix(s[i:], "//") {
			return strings.Trim(s[:i], " \t")
		}
	}
	return strings.Trim(s, " \t")
}

func (id Identity) String() string { return fmt.Sprintf("%s:%s", id.File, id.Name) }
