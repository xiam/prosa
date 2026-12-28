package gogen

import (
	"io"
	"strconv"
	"strings"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	f "github.com/xiam/prosa/fragments"
)

const maxWitnessBytes = 256

type witnessRule struct {
	id   scan.TokenType
	rule scan.Rule
}

type witnessLexer struct {
	builder lexicalBuilder
	rules   []witnessRule
	kinds   map[scan.TokenType]string
	byKind  map[string]*f.Declaration
	samples map[string]string
}

func newWitnessLexer(g *generator) *witnessLexer {
	lex := &witnessLexer{
		builder: lexicalBuilder{g: g, rules: map[f.Identity]scan.Rule{}, classes: map[f.Identity]core.Class{}},
		kinds:   map[scan.TokenType]string{},
		byKind:  map[string]*f.Declaration{},
		samples: map[string]string{},
	}
	// Match the generated scanner's active named rules, followed by
	// inline literals. A blank public kind denotes skipped trivia.
	for _, d := range g.declarations {
		if d.Kind != "token" && d.Kind != "skip" {
			continue
		}
		r, err := lex.builder.declaration(d)
		if err != nil {
			return &witnessLexer{}
		}
		kind := ""
		if d.Kind == "token" {
			kind = d.FlatName
			lex.byKind[kind] = d
		}
		lex.add(kind, r)
	}
	for i, literal := range g.literals {
		lex.add("$literal"+strconv.Itoa(i), core.Literal(literal))
	}
	return lex
}

func (lex *witnessLexer) add(kind string, rule scan.Rule) {
	id := scan.TokenType("$" + strconv.Itoa(len(lex.rules)))
	lex.rules = append(lex.rules, witnessRule{id, rule})
	lex.kinds[id] = kind
}

func (lex *witnessLexer) witness(operands []shadowOperand) shadowWitness {
	parts := make([]string, 0, len(operands))
	size := 0
	for _, operand := range operands {
		part := operand.text
		if operand.kind != "" {
			d := lex.byKind[operand.kind]
			if d == nil {
				return shadowWitness{}
			}
			var exists bool
			part, exists = lex.samples[operand.kind]
			if !exists {
				steps := 1024
				part, _ = lex.sample(d, d.Expression, maxWitnessBytes, &steps)
				lex.samples[operand.kind] = part
			}
		}
		size += len(part)
		if part == "" || size > maxWitnessBytes {
			return shadowWitness{}
		}
		parts = append(parts, part)
	}
	for _, separator := range []string{"", " "} {
		if size+(len(parts)-1)*len(separator) > maxWitnessBytes {
			break
		}
		input := strings.Join(parts, separator)
		if tokens := lex.match(input, operands); tokens != nil {
			return shadowWitness{tokens, strconv.Quote(input)}
		}
	}
	return shadowWitness{}
}

func (lex *witnessLexer) match(input string, operands []shadowOperand) []shadowOperand {
	scanner := scan.New(strings.NewReader(input))
	for _, rule := range lex.rules {
		if err := scanner.AddRule(rule.id, rule.rule); err != nil {
			return nil
		}
	}
	tokens := make([]shadowOperand, 0, len(operands))
	for {
		t, err := scanner.Next()
		if err == io.EOF && len(tokens) == len(operands) {
			return tokens
		}
		if err != nil || t.Type() == scan.TokenTypeUnknown {
			return nil
		}
		kind := lex.kinds[t.Type()]
		if kind == "" {
			continue
		}
		text := t.Text()
		if len(tokens) == len(operands) {
			return nil
		}
		want := operands[len(tokens)]
		if want.kind != "" && want.kind != kind || want.text != "" && want.text != text {
			return nil
		}
		tokens = append(tokens, shadowOperand{kind, text})
	}
}

// Pick one bounded candidate per lexical expression. The scanner validates
// every assembled witness, including competition from longer or earlier rules.
func (lex *witnessLexer) sample(d *f.Declaration, e *f.Expr, limit int, steps *int) (string, bool) {
	if *steps == 0 {
		return "", false
	}
	*steps--
	switch e.Kind {
	case f.ReferenceExpr:
		ref, _ := lex.builder.g.lookup(e.Reference.Identity)
		if ref.Kind == "class" {
			return classSample(lex.builder.class(ref, ref.Expression), limit)
		}
		return lex.sample(ref, ref.Expression, limit, steps)
	case f.InlineClass:
		return classSample(lex.builder.class(d, e.Children[0]), limit)
	case f.Literal:
		if len(e.Text) <= limit {
			return e.Text, true
		}
	case f.Optional, f.ZeroOrMore:
		return "", true
	case f.Group, f.OneOrMore, f.Fold, f.ASCIIFold:
		return lex.sample(d, e.Children[0], limit, steps)
	case f.Exact:
		n, _ := strconv.Atoi(e.Count)
		if n == 0 {
			return "", true
		}
		part, ok := lex.sample(d, e.Children[0], limit/n, steps)
		if ok {
			return strings.Repeat(part, n), true
		}
	case f.Choice:
		for _, arm := range e.Children {
			if part, ok := lex.sample(d, arm, limit, steps); ok {
				return part, true
			}
		}
	case f.Sequence:
		var sample strings.Builder
		for _, child := range e.Children {
			part, ok := lex.sample(d, child, limit-sample.Len(), steps)
			if !ok {
				return "", false
			}
			sample.WriteString(part)
		}
		return sample.String(), true
	}
	return "", false
}

func classSample(class core.Class, limit int) (string, bool) {
	const common = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 _\t\néα色"
	for _, r := range common {
		if class(r) && len(string(r)) <= limit {
			return string(r), true
		}
	}
	for r := '!'; r <= '~' && limit > 0; r++ {
		if class(r) {
			return string(r), true
		}
	}
	return "", false
}
