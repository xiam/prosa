package recognitionoracle

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	f "github.com/xiam/prosa/fragments"
)

const (
	maxExact                = 64
	maxLexicalRepeatProduct = 1_000
	defaultFuel             = 100_000
)

var (
	errUnsupported = errors.New("unsupported by the reference evaluator")
	errFuel        = errors.New("reference evaluator fuel exhausted")
)

type settings struct {
	Entry        string `json:"entry"`
	ChoicePolicy string `json:"choicePolicy"`
	Lookahead    *int   `json:"lookahead"`
}

type slice struct {
	Kind  string `json:"kind"`
	Bytes [2]int `json:"bytes"`
	Text  string `json:"text"`
}

type tree struct {
	slice
	Fields map[string][]slice `json:"fields,omitempty"`
}

type oracle struct {
	entry  string
	lexer  []rule
	parser matcher
}

type rule struct {
	kind string
	re   *regexp.Regexp
}

// prepare consumes resolved grammar syntax only. Execution uses a standard
// library regexp scanner and an independent interpreter over the token stream.
func prepare(program *f.Program, cfg settings) (*oracle, error) {
	switch cfg.ChoicePolicy {
	case "first":
		if cfg.Lookahead == nil || *cfg.Lookahead != 1 {
			return nil, unsupported("First requires the default one-token budget")
		}
	case "longest":
		if cfg.Lookahead != nil {
			return nil, unsupported("Longest has no lookahead override")
		}
	default:
		return nil, unsupported("choice policy %q", cfg.ChoicePolicy)
	}
	entry := program.Selected
	if entry == nil || entry.Name != cfg.Entry || entry.Kind != "root" && entry.Kind != "node" {
		return nil, unsupported("entry must select one standalone root or node")
	}
	ref := &oracle{entry: entry.FlatName}
	referenced := make(map[f.Identity]bool)
	collectTokenReferences(entry.Expression, referenced)
	tokens := make(map[f.Identity]string)
	for _, decl := range program.Declarations {
		switch decl.Kind {
		case "skip":
			return nil, unsupported("skip %s", decl.Name)
		case "token":
			// A language root has all active named tokens. A selected node
			// has only the named tokens in its body.
			if program.Language == "" && !referenced[decl.ID] {
				continue
			}
			pattern, err := lexicalPattern(program, decl.Expression, maxLexicalRepeatProduct)
			if err != nil {
				return nil, fmt.Errorf("token %s: %w", decl.Name, err)
			}
			re, err := compileLexical(pattern)
			if err != nil {
				return nil, err
			}
			tokens[decl.ID] = decl.FlatName
			ref.lexer = append(ref.lexer, rule{kind: decl.FlatName, re: re})
		}
	}

	literalKinds := make(map[string]bool)
	registerLiteral := func(text string) {
		if literalKinds[text] {
			return
		}
		kind := fmt.Sprintf("$literal%d", len(literalKinds))
		literalKinds[text] = true
		// Validated nonempty ASCII literals are always compilable.
		re := regexp.MustCompile("^" + regexp.QuoteMeta(text))
		ref.lexer = append(ref.lexer, rule{kind: kind, re: re})
	}
	parser, err := compileNode(entry.Expression, cfg.ChoicePolicy, tokens, registerLiteral)
	if err != nil {
		return nil, err
	}
	ref.parser = parser
	return ref, nil
}

func collectTokenReferences(e *f.Expr, referenced map[f.Identity]bool) {
	if ref := e.Reference; ref != nil && !ref.External && ref.Kind == "token" {
		referenced[ref.Identity] = true
	}
	for _, child := range e.Children {
		collectTokenReferences(child, referenced)
	}
}

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUnsupported, fmt.Sprintf(format, args...))
}

func ascii(text string) bool {
	for i := range len(text) {
		if text[i] >= 0x80 {
			return false
		}
	}
	return true
}

func exactCount(e *f.Expr) (int, error) {
	n, err := strconv.Atoi(e.Count)
	if err != nil || n < 0 || n > maxExact {
		return 0, unsupported("exact count %q exceeds the supported range 0..%d", e.Count, maxExact)
	}
	return n, nil
}

func compileLexical(pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("^(?:" + pattern + ")")
	if err != nil {
		return nil, unsupported("lexical expression: %v", err)
	}
	if re.MatchString("") {
		return nil, unsupported("nullable token")
	}
	re.Longest()
	return re, nil
}

func lexicalPattern(program *f.Program, e *f.Expr, repeatBudget int) (string, error) {
	switch e.Kind {
	case f.Literal:
		if !ascii(e.Text) {
			return "", unsupported("non-ASCII literal %q", e.Text)
		}
		return regexp.QuoteMeta(e.Text), nil
	case f.InlineClass, f.ReferenceExpr:
		class, err := classPattern(program, e, map[f.Identity]bool{})
		if err != nil {
			return "", err
		}
		return "[" + class + "]", nil
	case f.Choice:
		arms := make([]string, 0, len(e.Children))
		for _, child := range e.Children {
			arm, err := lexicalPattern(program, child, repeatBudget)
			if err != nil {
				return "", err
			}
			arms = append(arms, arm)
		}
		return "(?:" + strings.Join(arms, "|") + ")", nil
	case f.Sequence:
		var pattern strings.Builder
		for _, child := range e.Children {
			part, err := lexicalPattern(program, child, repeatBudget)
			if err != nil {
				return "", err
			}
			pattern.WriteString(part)
		}
		return pattern.String(), nil
	case f.Group:
		return lexicalPattern(program, e.Children[0], repeatBudget)
	case f.Optional, f.Exact, f.OneOrMore:
		child := e.Children[0]
		if e.Kind == f.OneOrMore && child.Kind != f.InlineClass && child.Kind != f.ReferenceExpr {
			return "", unsupported("lexical + requires an ASCII class")
		}
		suffix := "?"
		switch e.Kind {
		case f.OneOrMore:
			suffix = "+"
		case f.Exact:
			count, err := exactCount(e)
			if err != nil {
				return "", err
			}
			if count > repeatBudget {
				return "", unsupported("nested lexical exact count exceeds a product of %d", maxLexicalRepeatProduct)
			}
			if count == 0 {
				// The operand still has to compile on its own.
				repeatBudget = maxLexicalRepeatProduct
			} else {
				repeatBudget /= count
			}
			suffix = fmt.Sprintf("{%d}", count)
		}
		body, err := lexicalPattern(program, child, repeatBudget)
		if err != nil {
			return "", err
		}
		return "(?:" + body + ")" + suffix, nil
	default:
		return "", unsupported("lexical %s", e.Kind)
	}
}

// Each class atom is rendered as a byte escape so class metacharacters remain
// literal. Alternation inside an ASCII class is set union.
func classPattern(program *f.Program, e *f.Expr, active map[f.Identity]bool) (string, error) {
	switch e.Kind {
	case f.Scalar, f.Literal:
		if e.Text == "" || !ascii(e.Text) {
			return "", unsupported("class atom %q must contain ASCII bytes", e.Text)
		}
		var atoms strings.Builder
		for i := range len(e.Text) {
			fmt.Fprintf(&atoms, "\\x%02x", e.Text[i])
		}
		return atoms.String(), nil
	case f.Range:
		lo, err := classPattern(program, e.Children[0], active)
		if err != nil {
			return "", err
		}
		hi, err := classPattern(program, e.Children[1], active)
		return lo + "-" + hi, err
	case f.InlineClass, f.Group:
		return classPattern(program, e.Children[0], active)
	case f.Choice:
		var members strings.Builder
		for _, child := range e.Children {
			part, err := classPattern(program, child, active)
			if err != nil {
				return "", err
			}
			members.WriteString(part)
		}
		return members.String(), nil
	case f.ReferenceExpr:
		ref := e.Reference
		if ref.External {
			return "", unsupported("host callback %s", ref.Identity.Name)
		}
		if ref.Kind != "class" {
			return "", unsupported("lexical reference to %s %s", ref.Kind, ref.Identity.Name)
		}
		if active[ref.Identity] {
			return "", unsupported("recursive class %s", ref.Identity.Name)
		}
		decl, ok := program.Lookup(ref.Identity)
		if !ok {
			return "", unsupported("unresolved class %s", ref.Identity.Name)
		}
		active[ref.Identity] = true
		result, err := classPattern(program, decl.Expression, active)
		delete(active, ref.Identity)
		return result, err
	default:
		return "", unsupported("class %s", e.Kind)
	}
}

type session struct {
	tokens []slice
	fuel   int
}

func (s *session) spend(cost int) error {
	if cost > s.fuel {
		return errFuel
	}
	s.fuel -= cost
	return nil
}

func (ref *oracle) evaluate(input string, fuel int) (*tree, error) {
	s := session{fuel: fuel}
	for pos := 0; pos < len(input); {
		var best slice
		for _, rule := range ref.lexer {
			if err := s.spend(1 + len(input) - pos); err != nil {
				return nil, err
			}
			loc := rule.re.FindStringIndex(input[pos:])
			if loc != nil && pos+loc[1] > best.Bytes[1] {
				end := pos + loc[1]
				best = slice{Kind: rule.kind, Bytes: [2]int{pos, end}, Text: input[pos:end]}
			}
		}
		if best.Bytes[1] == 0 {
			return nil, nil
		}
		s.tokens = append(s.tokens, best)
		pos = best.Bytes[1]
	}
	match, err := ref.parser(&s, 0)
	if err != nil {
		return nil, err
	}
	if !match.accept || match.end != len(s.tokens) {
		return nil, nil
	}
	end := 0
	if match.end > 0 {
		end = s.tokens[match.end-1].Bytes[1]
	}
	result := &tree{slice: slice{Kind: ref.entry, Bytes: [2]int{0, end}, Text: input[:end]}}
	if len(match.captures) > 0 {
		result.Fields = make(map[string][]slice)
		for _, field := range match.captures {
			result.Fields[field.name] = append(result.Fields[field.name], field.token)
		}
	}
	return result, nil
}

type capture struct {
	name  string
	token slice
}

type trial struct {
	accept   bool
	end      int
	captures []capture
}

type matcher func(*session, int) (trial, error)

func compileNode(e *f.Expr, policy string, tokens map[f.Identity]string, literal func(string)) (matcher, error) {
	var match matcher
	switch e.Kind {
	case f.ReferenceExpr:
		ref := e.Reference
		if ref.External {
			return nil, unsupported("host callback %s", ref.Identity.Name)
		}
		kind, ok := tokens[ref.Identity]
		if !ok {
			return nil, unsupported("node calls (including recursion): %s", ref.Identity.Name)
		}
		match = consume(func(token slice) bool { return token.Kind == kind })
	case f.Literal:
		if e.Text == "" || !ascii(e.Text) {
			return nil, unsupported("expected a nonempty ASCII node literal")
		}
		literal(e.Text)
		match = consume(func(token slice) bool { return token.Text == e.Text })
	case f.Choice, f.Sequence, f.Group:
		parts := make([]matcher, 0, len(e.Children))
		for _, child := range e.Children {
			part, err := compileNode(child, policy, tokens, literal)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		}
		if e.Kind != f.Choice || len(parts) == 1 {
			match = sequence(parts)
		} else if len(parts) == 2 {
			match = choice(policy, parts[0], parts[1])
		} else {
			return nil, unsupported("expected a two-arm choice, got %d arms", len(parts))
		}
	case f.Exact, f.Optional, f.Capture:
		child := e.Children[0]
		part, err := compileNode(child, policy, tokens, literal)
		if err != nil {
			return nil, err
		}
		switch e.Kind {
		case f.Exact:
			n, err := exactCount(e)
			if err != nil {
				return nil, err
			}
			parts := make([]matcher, n)
			for i := range parts {
				parts[i] = part
			}
			match = sequence(parts)
		case f.Optional:
			match = func(s *session, pos int) (trial, error) {
				result, err := part(s, pos)
				if err == nil && !result.accept && result.end == pos {
					result.accept = true
				}
				return result, err
			}
		case f.Capture:
			if child.Kind != f.ReferenceExpr && child.Kind != f.Literal {
				return nil, unsupported("capture %s must bind a single token operand", e.Text)
			}
			match = func(s *session, pos int) (trial, error) {
				result, err := part(s, pos)
				if err == nil && result.accept {
					tok := s.tokens[pos]
					result.captures = []capture{{name: e.Text, token: tok}}
				}
				return result, err
			}
		}
	default:
		return nil, unsupported("node %s", e.Kind)
	}
	return func(s *session, pos int) (trial, error) {
		if err := s.spend(1); err != nil {
			return trial{}, err
		}
		return match(s, pos)
	}, nil
}

func consume(pred func(slice) bool) matcher {
	return func(s *session, pos int) (trial, error) {
		if pos < len(s.tokens) && pred(s.tokens[pos]) {
			return trial{accept: true, end: pos + 1}, nil
		}
		return trial{end: pos}, nil
	}
}

func sequence(parts []matcher) matcher {
	return func(s *session, pos int) (trial, error) {
		var captures []capture
		for _, part := range parts {
			result, err := part(s, pos)
			if err != nil || !result.accept {
				return result, err
			}
			pos = result.end
			captures = append(captures, result.captures...)
		}
		return trial{accept: true, end: pos, captures: captures}, nil
	}
}

func choice(policy string, left, right matcher) matcher {
	return func(s *session, pos int) (trial, error) {
		first, err := left(s, pos)
		if err != nil {
			return trial{}, err
		}
		if policy == "first" {
			if first.accept || first.end > pos {
				return first, nil
			}
			return right(s, pos)
		}
		second, err := right(s, pos)
		if err != nil {
			return trial{}, err
		}
		if second.accept && (!first.accept || second.end > first.end) {
			return second, nil
		}
		if first.accept {
			return first, nil
		}
		return trial{end: pos}, nil
	}
}
