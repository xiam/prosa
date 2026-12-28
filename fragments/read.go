package fragments

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	scan "github.com/xiam/bytescan"
	"github.com/xiam/bytescan/rules/core"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

// Syntax is a retained LeafKit production. Tokens belong directly to this
// production; Children retain nested productions in source order.
type Syntax struct {
	info     tree.Envelope
	Tokens   []p.Token
	Children []*Syntax
}

func (n *Syntax) Info() tree.Envelope { return n.info }
func (n *Syntax) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.Children) {
		return nil, false
	}
	return n.Children[i], true
}

// Span excludes layout preceding this production, unlike the parser's mark span.
func (n *Syntax) Span() tree.Span {
	s := n.info.Span
	s.Start = s.End
	for _, t := range n.Tokens {
		if t.Span.Start < s.Start {
			s.Start = t.Span.Start
		}
	}
	for _, c := range n.Children {
		if v := c.Span(); v.Start < s.Start {
			s.Start = v.Start
		}
	}
	return s
}
func (n *Syntax) tokens() []p.Token {
	out := append([]p.Token(nil), n.Tokens...)
	for _, c := range n.Children {
		out = append(out, c.tokens()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Span.Start < out[j].Span.Start })
	return out
}

// Definition is one parsed canonical file, independent of any grammar root.
// Imports reference shared Definitions, forming a DAG after cycle checking.
type Definition struct {
	info    tree.Envelope
	Path    string
	Source  string
	AST     *Syntax
	Imports []*Import
}

func (d *Definition) Info() tree.Envelope { return d.info }
func (d *Definition) Child(i int) (tree.Node, bool) {
	if i == 0 {
		return d.AST, true
	}
	if i > 0 && i <= len(d.Imports) {
		return d.Imports[i-1], true
	}
	return nil, false
}

// Import retains its defining-file location and the canonical target root.
type Import struct {
	info        tree.Envelope
	Alias, Path string
	Target      *Definition
}

func (i *Import) Info() tree.Envelope { return i.info }
func (i *Import) Child(n int) (tree.Node, bool) {
	if n == 0 {
		return i.Target, true
	}
	return nil, false
}

func identifierStart(r rune) bool { return r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
func identifierPart(r rune) bool  { return identifierStart(r) || r >= '0' && r <= '9' }
func identifierRule(s scan.Symbol) (scan.Rule, scan.State) {
	if !identifierStart(s.Rune()) || s.IsEOF() {
		return nil, scan.StateReject
	}
	return identifierTail, scan.StateAccept
}
func identifierTail(s scan.Symbol) (scan.Rule, scan.State) {
	if !s.IsEOF() && identifierPart(s.Rune()) {
		return identifierTail, scan.StateAccept
	}
	return nil, scan.StateReject
}
func isHexDigit(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
}

func hexValue(b byte) rune {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0')
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10
	default:
		return rune(b-'A') + 10
	}
}

func stringHex(remaining int) scan.Rule {
	return func(s scan.Symbol) (scan.Rule, scan.State) {
		if s.IsEOF() || !isHexDigit(s.Rune()) {
			return nil, scan.StateReject
		}
		if remaining == 1 {
			return stringTail(false), scan.StateContinue
		}
		return stringHex(remaining - 1), scan.StateContinue
	}
}

func stringRule(s scan.Symbol) (scan.Rule, scan.State) {
	if s.Rune() != '"' || s.IsEOF() {
		return nil, scan.StateReject
	}
	return stringTail(false), scan.StateContinue
}
func stringTail(escaped bool) scan.Rule {
	return func(s scan.Symbol) (scan.Rule, scan.State) {
		if s.IsEOF() || s.Rune() == '\r' || s.Rune() == '\n' {
			return nil, scan.StateReject
		}
		if escaped {
			switch s.Rune() {
			case '"', '\\', 'n', 'r', 't':
				return stringTail(false), scan.StateContinue
			case 'x':
				return stringHex(2), scan.StateContinue
			case 'u':
				return stringHex(4), scan.StateContinue
			default:
				return nil, scan.StateReject
			}
		}
		if s.Rune() == '"' {
			return nil, scan.StateAccept
		}
		return stringTail(s.Rune() == '\\'), scan.StateContinue
	}
}

func decodeStringLiteral(raw string) (string, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", fmt.Errorf("unterminated or invalid string")
	}
	var out strings.Builder
	for i := 1; i < len(raw)-1; {
		if raw[i] != '\\' {
			out.WriteByte(raw[i])
			i++
			continue
		}
		if i+1 >= len(raw)-1 {
			return "", fmt.Errorf("unterminated escape in string")
		}
		switch raw[i+1] {
		case '"':
			out.WriteByte('"')
			i += 2
		case '\\':
			out.WriteByte('\\')
			i += 2
		case 'n':
			out.WriteByte('\n')
			i += 2
		case 'r':
			out.WriteByte('\r')
			i += 2
		case 't':
			out.WriteByte('\t')
			i += 2
		case 'x':
			if i+4 > len(raw)-1 || !isHexDigit(rune(raw[i+2])) || !isHexDigit(rune(raw[i+3])) {
				return "", fmt.Errorf("invalid \\x escape in string")
			}
			v := hexValue(raw[i+2])<<4 | hexValue(raw[i+3])
			out.WriteRune(v)
			i += 4
		case 'u':
			if i+6 > len(raw)-1 || !isHexDigit(rune(raw[i+2])) || !isHexDigit(rune(raw[i+3])) || !isHexDigit(rune(raw[i+4])) || !isHexDigit(rune(raw[i+5])) {
				return "", fmt.Errorf("invalid \\u escape in string")
			}
			v := hexValue(raw[i+2])<<12 | hexValue(raw[i+3])<<8 | hexValue(raw[i+4])<<4 | hexValue(raw[i+5])
			if v >= 0xD800 && v <= 0xDFFF {
				return "", fmt.Errorf("invalid UTF-16 surrogate escape \\u%s", raw[i+2:i+6])
			}
			out.WriteRune(v)
			i += 6
		default:
			return "", fmt.Errorf("invalid escape \\%c in string", raw[i+1])
		}
	}
	return out.String(), nil
}
func unicodeClassRule(s scan.Symbol) (scan.Rule, scan.State) {
	if s.IsEOF() || s.Rune() != '\\' {
		return nil, scan.StateReject
	}
	return func(s scan.Symbol) (scan.Rule, scan.State) {
		if s.IsEOF() || s.Rune() != 'p' {
			return nil, scan.StateReject
		}
		return func(s scan.Symbol) (scan.Rule, scan.State) {
			if s.IsEOF() || s.Rune() != '{' {
				return nil, scan.StateReject
			}
			return func(s scan.Symbol) (scan.Rule, scan.State) {
				if s.IsEOF() || !identifierStart(s.Rune()) {
					return nil, scan.StateReject
				}
				return unicodeClassTail, scan.StateContinue
			}, scan.StateContinue
		}, scan.StateContinue
	}, scan.StateContinue
}
func unicodeClassTail(s scan.Symbol) (scan.Rule, scan.State) {
	if s.IsEOF() {
		return nil, scan.StateReject
	}
	if s.Rune() == '}' {
		return nil, scan.StateAccept
	}
	if identifierPart(s.Rune()) {
		return unicodeClassTail, scan.StateContinue
	}
	return nil, scan.StateReject
}
func commentRule(s scan.Symbol) (scan.Rule, scan.State) {
	if s.Rune() != '/' || s.IsEOF() {
		return nil, scan.StateReject
	}
	return func(s scan.Symbol) (scan.Rule, scan.State) {
		if s.Rune() != '/' || s.IsEOF() {
			return nil, scan.StateReject
		}
		return commentTail, scan.StateAccept
	}, scan.StateContinue
}
func commentTail(s scan.Symbol) (scan.Rule, scan.State) {
	if s.IsEOF() || s.Rune() == '\r' || s.Rune() == '\n' {
		return nil, scan.StateReject
	}
	return commentTail, scan.StateAccept
}

// Diagnostic locates a reader or linker problem in its defining source.
type Diagnostic struct {
	Span    tree.Span
	Line    int
	Message string
}

func (d *Diagnostic) Error() string {
	return fmt.Sprintf("%s:%d at byte %d: %s", d.Span.Source, d.Line, d.Span.Start, d.Message)
}
func syntaxError(source string, input string, at int, format string, args ...any) error {
	line := 1
	for i := 0; i < at && i < len(input); i++ {
		if input[i] == '\r' {
			line++
			if i+1 < at && input[i+1] == '\n' {
				i++
			}
		} else if input[i] == '\n' {
			line++
		}
	}
	return &Diagnostic{Span: tree.Span{Source: tree.SourceID(source), Start: at, End: at}, Line: line, Message: fmt.Sprintf(format, args...)}
}

func tokenize(source, input string) ([]p.Token, error) {
	if !utf8.ValidString(input) {
		for at := 0; at < len(input); {
			r, width := utf8.DecodeRuneInString(input[at:])
			if r == utf8.RuneError && width == 1 {
				return nil, syntaxError(source, input, at, "invalid UTF-8")
			}
			at += width
		}
	}
	lx := scan.New(strings.NewReader(input))
	lx.MustAddRule("space", core.RuneRun(core.RuneSet(" \t")))
	lx.MustAddRule("comment", commentRule)
	lx.MustAddRule("name", identifierRule)
	digits := core.RuneRun(core.RuneSet("0123456789"))
	lx.MustAddRule("version-number", core.Sequence(digits, core.Literal("."), digits, core.Literal("."), digits))
	lx.MustAddRule("uint", digits)
	lx.MustAddRule("string", stringRule)
	lx.MustAddRule("unicode-class", unicodeClassRule)
	lx.MustAddRule("ascii-fold", core.Literal("ascii:"))
	lx.MustAddRule("nl", core.AnyLiteral("\r\n", "\r", "\n"))
	lx.MustAddRule("->", core.Literal("->"))
	for _, r := range "=.|@^()[]{}?*+-;&!" {
		lx.MustAddRule(scan.TokenType(string(r)), core.Literal(string(r)))
	}
	var out []p.Token
	depth := 0
	bracedBody, afterEquals := false, false
	for {
		t, e := lx.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		k, raw, at := string(t.Type()), t.Text(), t.ByteOffset()
		if k == "space" || k == "comment" {
			continue
		}
		if t.Type() == scan.TokenTypeUnknown {
			msg := "unexpected character"
			if raw == "\"" {
				msg = "unterminated or invalid string"
			} else if raw == "\\" && strings.HasPrefix(input[at:], "\\p") {
				msg = "invalid or unterminated Unicode class"
			}
			return nil, syntaxError(source, input, at, msg)
		}
		if k == "string" {
			if _, err := decodeStringLiteral(raw); err != nil {
				return nil, syntaxError(source, input, at, "%s", err)
			}
		}
		if k == "ascii-fold" {
			if at+len(raw) >= len(input) || (input[at+len(raw)] != '"' && input[at+len(raw)] != '[') {
				return nil, syntaxError(source, input, at, "ascii: prefix must immediately precede a string or class")
			}
		}
		if k == "name" {
			if strings.Contains(" language version import as class pattern token skip node anyof expr root ", " "+raw+" ") {
				k = raw
			} else if raw == "i" && at+1 < len(input) && (input[at+1] == '"' || input[at+1] == '[') {
				k = "fold"
			}
		}
		if k == "nl" && bracedBody {
			continue
		}
		if k == "{" {
			if afterEquals {
				bracedBody = true
			}
			depth++
		}
		if k == "}" {
			depth--
			if depth == 0 {
				bracedBody = false
			}
		}
		afterEquals = k == "="
		out = append(out, p.Token{Kind: p.TokenKind(k), Text: raw, Span: tree.Span{Source: tree.SourceID(source), Start: at, End: at + len(raw)}})
	}
	return out, nil
}

type syntaxSource struct {
	id     tree.SourceID
	tokens []p.Token
	end    int
}

func (s *syntaxSource) Begin() (tree.SourceID, p.Mark) { return s.id, p.Mark{} }
func (*syntaxSource) DiscardBefore(int)                {}
func (s *syntaxSource) Read(m p.Mark, _ p.Request) (p.Read, error) {
	i := sort.Search(len(s.tokens), func(i int) bool { return s.tokens[i].Span.End > m.Byte })
	if i == len(s.tokens) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: s.end}}, nil
	}
	t := s.tokens[i]
	return p.Read{Status: p.TokenReady, Token: t, Next: p.Mark{Byte: t.Span.End}}, nil
}
func grammar() p.Grammar {
	tok := func(k string) p.Rule { return p.Tok(p.Kind(p.TokenKind(k))) }
	// Alternatives have distinct first-token kinds; commit before deep errors.
	choice := func(r ...p.Rule) p.Rule { return p.Choose(p.ChoiceSpec{Policy: p.First}, r...) }
	makeRule := func(k string, r p.Rule) p.Rule { return p.Make(k, tree.Kind(k), r) }
	plus := func(r p.Rule) p.Rule { return p.Seq(r, p.Many(r)) }
	ref := p.Ref
	rules := map[string]p.Rule{}
	rules["reference"] = makeRule("reference", p.Seq(tok("name"), p.Opt(p.Seq(tok("."), tok("name")))))
	rules["scalar"] = makeRule("scalar", choice(tok("name"), tok("uint"), tok("string")))
	rules["literal"] = makeRule("literal", tok("string"))
	rules["range"] = makeRule("range", p.Seq(ref("scalar"), p.Opt(p.Seq(tok("-"), ref("scalar")))))
	rules["class-reference"] = makeRule("class-reference", p.Seq(tok("@"), ref("reference")))
	rules["class-group"] = makeRule("group", p.Seq(tok("("), ref("class-choice"), tok(")")))
	rules["inline-class"] = makeRule("inline-class", p.Seq(tok("["), ref("class-choice"), tok("]")))
	rules["fold"] = makeRule("fold", p.Seq(tok("fold"), choice(ref("literal"), ref("inline-class"))))
	rules["ascii-fold"] = makeRule("ascii-fold", p.Seq(tok("ascii-fold"), choice(ref("literal"), ref("inline-class"))))
	rules["unicode-class"] = makeRule("unicode-class", tok("unicode-class"))
	rules["complement"] = makeRule("complement", p.Seq(tok("^"), ref("member")))
	rules["member"] = choice(ref("complement"), ref("class-reference"), ref("class-group"), ref("inline-class"), ref("fold"), ref("ascii-fold"), ref("unicode-class"), ref("range"))
	rules["class-choice"] = makeRule("choice", p.Seq(ref("member"), p.Many(p.Seq(tok("|"), ref("member")))))
	rules["count"] = choice(makeRule("optional", tok("?")), makeRule("zero-or-more", tok("*")), makeRule("one-or-more", tok("+")), makeRule("exact", p.Seq(tok("{"), tok("uint"), tok("}"))))
	rules["capture"] = makeRule("capture", p.Seq(tok("->"), tok("name")))
	for _, mode := range []string{"lex", "node"} {
		atom := []p.Rule{ref("literal"), ref("reference"), makeRule("group", p.Seq(tok("("), ref(mode+"-choice"), tok(")")))}
		suffix := ref("count")
		if mode == "lex" {
			atom = append(atom, ref("inline-class"), ref("fold"), ref("ascii-fold"))
			rules[mode+"-term"] = makeRule("term", p.Seq(choice(atom...), p.Opt(suffix)))
		} else {
			rules["node-atom"] = choice(atom...)
			rules["lookahead-pos"] = makeRule("lookahead-pos", p.Seq(tok("&"), ref("node-atom")))
			rules["lookahead-neg"] = makeRule("lookahead-neg", p.Seq(tok("!"), ref("node-atom")))
			suffix = choice(suffix, ref("capture"))
			rules[mode+"-term"] = makeRule("term", p.Seq(choice(ref("lookahead-pos"), ref("lookahead-neg"), ref("node-atom")), p.Opt(suffix)))
		}
		rules[mode+"-sequence"] = makeRule("sequence", plus(ref(mode+"-term")))
		rules[mode+"-choice"] = makeRule("choice", p.Seq(ref(mode+"-sequence"), p.Many(p.Seq(tok("|"), ref(mode+"-sequence")))))
	}
	rules["op-match"] = choice(ref("literal"), ref("reference"))
	rules["op-kind"] = makeRule("op-kind", p.Seq(tok("as"), tok("name")))
	rules["op-tail"] = makeRule("op-tail", p.Seq(p.Tok(p.Word("tail")), ref("node-choice")))
	rules["expr-atom"] = makeRule("expr-atom", p.Seq(p.Tok(p.Word("atom")), ref("node-choice")))
	rules["expr-prefix"] = makeRule("expr-prefix", p.Seq(p.Tok(p.Word("prefix")), tok("uint"), ref("op-match"), p.Opt(ref("op-kind"))))
	rules["expr-infix"] = makeRule("expr-infix", p.Seq(p.Tok(p.Word("infix")), choice(p.Tok(p.Word("left")), p.Tok(p.Word("right")), p.Tok(p.Word("nonassoc"))), tok("uint"), ref("op-match"), p.Opt(ref("op-kind"))))
	rules["expr-postfix"] = makeRule("expr-postfix", p.Seq(p.Tok(p.Word("postfix")), tok("uint"), ref("op-match"), p.Opt(ref("op-kind")), p.Opt(ref("op-tail"))))
	rules["expr-op"] = choice(ref("expr-prefix"), ref("expr-infix"), ref("expr-postfix"))
	rules["expr-more"] = p.Seq(tok(";"), p.Opt(p.Seq(ref("expr-op"), p.Opt(ref("expr-more")))))
	rules["expr-body"] = makeRule("expr-body", p.Seq(ref("expr-atom"), p.Opt(ref("expr-more"))))
	var declarations []p.Rule
	for _, k := range []string{"class", "pattern", "token", "skip", "node", "anyof", "expr", "root"} {
		mode := "lex-choice"
		if k == "class" {
			mode = "class-choice"
		}
		if k == "node" || k == "anyof" || k == "root" {
			mode = "node-choice"
		}
		if k == "expr" {
			mode = "expr-body"
		}
		body := makeRule("body", choice(ref(mode), p.Seq(tok("{"), ref(mode), tok("}"))))
		declarations = append(declarations, makeRule(k, p.Seq(tok(k), tok("name"), tok("="), body)))
	}
	declarations = append(declarations, makeRule("language", p.Seq(tok("language"), tok("name"))), makeRule("version", p.Seq(tok("version"), tok("version-number"))), makeRule("import", p.Seq(tok("import"), tok("string"), p.Opt(p.Seq(tok("as"), tok("name"))))))
	rules["declaration"] = choice(declarations...)
	rules["file"] = p.Many(choice(tok("nl"), p.Seq(ref("declaration"), choice(p.At(p.Kind("nl")), p.At(p.EndOfFile())))))
	return p.Grammar{Start: "file", Rules: rules}
}

// Read parses modern Prosa syntax only. Linking performs namespace, kind and
// entry validation; no imports are opened here.
func Read(source, input string) (*Definition, error) {
	return ReadWithLimits(source, input, p.Limits{})
}

// ReadWithLimits parses with caller-selected finite LeafKit work limits.
// Zero fields retain LeafKit defaults.
func ReadWithLimits(source, input string, limits p.Limits) (*Definition, error) {
	tokens, err := tokenize(source, input)
	if err != nil {
		return nil, err
	}
	builders := p.Builders[*Syntax]{Node: func(b p.Build[*Syntax]) (*Syntax, error) {
		n := &Syntax{info: tree.NewEnvelope(b.Kind, b.Span)}
		for i := 0; i < b.Tokens.Len(); i++ {
			t, _ := b.Tokens.At(i)
			n.Tokens = append(n.Tokens, t)
		}
		for _, f := range b.Fields {
			n.Children = append(n.Children, f.Nodes...)
		}
		return n, nil
	}, File: func(sp tree.Span, children []*Syntax, _ []p.Trivia) (*Syntax, error) {
		return &Syntax{info: tree.NewEnvelope("definition", sp), Children: children}, nil
	}, Error: func(_ string, problem p.Problem) (*Syntax, error) {
		return nil, syntaxError(source, input, problem.Found.Point.Start, "expected declaration or nonempty expression")
	}}
	engine, err := p.Configure(grammar(), builders, limits)
	if err != nil {
		return nil, err
	}
	root, _, err := engine.Start(&syntaxSource{tree.SourceID(source), tokens, len(input)}, "").Run()
	if err != nil {
		var diagnostic *Diagnostic
		if errors.As(err, &diagnostic) {
			return nil, diagnostic
		}
		return nil, err
	}
	return &Definition{info: tree.NewEnvelope("definition-file", root.Info().Span), Path: source, Source: input, AST: root}, nil
}

func decoded(t p.Token) string {
	s, err := decodeStringLiteral(t.Text)
	if err != nil {
		s, _ = strconv.Unquote(t.Text)
	}
	return s
}
