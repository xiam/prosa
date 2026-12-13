// Package yaccimport parses Bison/Yacc (.y) grammars and mechanically desugars
// supported EBNF patterns into deterministic Prosa grammar fragments.
package yaccimport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PrecAssoc records the associativity of a Bison precedence declaration.
type PrecAssoc string

const (
	PrecLeft     PrecAssoc = "left"
	PrecRight    PrecAssoc = "right"
	PrecNonAssoc PrecAssoc = "nonassoc"
)

// TokenDecl records a %token declaration from the Bison declarations section.
type TokenDecl struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Alias     string `json:"alias,omitempty"`
	IsLiteral bool   `json:"isLiteral,omitempty"`
	Line      int    `json:"line"`
}

// PrecTier records one %left, %right, or %nonassoc line in ascending order.
type PrecTier struct {
	Level   int       `json:"level"`
	Assoc   PrecAssoc `json:"assoc"`
	Symbols []Symbol  `json:"symbols"`
	Line    int       `json:"line"`
}

// Symbol is one grammar token or nonterminal reference on a rule RHS or
// precedence declaration. IsLiteral is true for single-quoted Bison literals
// such as ';' or '+' (stored unquoted in Name).
type Symbol struct {
	Name      string `json:"name"`
	IsLiteral bool   `json:"isLiteral,omitempty"`
}

// Alternative is one ordered production alternative. An empty alternative
// (/*EMPTY*/ or %empty) has len(Symbols) == 0.
type Alternative struct {
	Symbols []Symbol `json:"symbols"`
	Prec    string   `json:"prec,omitempty"`
	Line    int      `json:"line"`
}

// Production is one Bison nonterminal and all of its ordered alternatives.
type Production struct {
	Name         string        `json:"name"`
	Line         int           `json:"line"`
	Alternatives []Alternative `json:"alternatives"`
}

// Grammar is the parsed representation of a Bison/Yacc (.y) input.
type Grammar struct {
	Start        string
	Tokens       []TokenDecl
	TokenAliases map[string]Symbol
	Precedence   []PrecTier
	Productions  []*Production
	ByName       map[string]*Production
}

// TotalAlternatives returns the sum of alternatives across all productions.
func (g *Grammar) TotalAlternatives() int {
	total := 0
	for _, p := range g.Productions {
		total += len(p.Alternatives)
	}
	return total
}

// VerifySHA256 compares the SHA-256 digest of data against expectedHex
// (accepting an optional "sha256:" prefix, case-insensitive).
func VerifySHA256(data []byte, expectedHex string) error {
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	want = strings.TrimPrefix(want, "sha256:")
	if len(want) != 64 {
		return fmt.Errorf("invalid sha256 digest %q: expected 64 hex characters", expectedHex)
	}
	if _, err := hex.DecodeString(want); err != nil {
		return fmt.Errorf("invalid sha256 digest %q: %w", expectedHex, err)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, want)
	}
	return nil
}

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokDirective // %token, %left, %prec, etc.
	tokTypeTag   // <type>
	tokCharLit   // 'x'
	tokStringLit // "..."
	tokColon     // :
	tokPipe      // |
	tokSemi      // ;
	tokSep       // %%
	tokNumber    // integer
	tokOther     // punctuation in declarations
)

type token struct {
	kind tokKind
	text string
	line int
}

type lexer struct {
	src  string
	pos  int
	line int
}

func (l *lexer) eof() bool { return l.pos >= len(l.src) }

func (l *lexer) peek() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	return l.src[l.pos]
}

func (l *lexer) peekAt(off int) byte {
	if l.pos+off >= len(l.src) {
		return 0
	}
	return l.src[l.pos+off]
}

func (l *lexer) advance() byte {
	c := l.src[l.pos]
	l.pos++
	if c == '\r' {
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
		}
		l.line++
	} else if c == '\n' {
		l.line++
	}
	return c
}

func (l *lexer) skipBlockComment() error {
	startLine := l.line
	l.advance() // '/'
	l.advance() // '*'
	for !l.eof() {
		if l.peek() == '*' && l.peekAt(1) == '/' {
			l.advance()
			l.advance()
			return nil
		}
		l.advance()
	}
	return fmt.Errorf("line %d: unterminated block comment", startLine)
}

func (l *lexer) skipLineComment() {
	for !l.eof() && l.peek() != '\n' && l.peek() != '\r' {
		l.advance()
	}
}

func (l *lexer) skipQuoted(quote byte) error {
	startLine := l.line
	l.advance() // opening quote
	for !l.eof() {
		c := l.advance()
		if c == '\\' {
			if !l.eof() {
				l.advance()
			}
			continue
		}
		if c == quote {
			return nil
		}
	}
	return fmt.Errorf("line %d: unterminated %c literal", startLine, quote)
}

func (l *lexer) skipPrologue() error {
	startLine := l.line
	l.advance() // '%'
	l.advance() // '{'
	for !l.eof() {
		c := l.peek()
		if c == '%' && l.peekAt(1) == '}' {
			l.advance()
			l.advance()
			return nil
		}
		if c == '/' && l.peekAt(1) == '*' {
			if err := l.skipBlockComment(); err != nil {
				return err
			}
			continue
		}
		if c == '/' && l.peekAt(1) == '/' {
			l.skipLineComment()
			continue
		}
		if c == '"' || c == '\'' {
			if err := l.skipQuoted(c); err != nil {
				return err
			}
			continue
		}
		l.advance()
	}
	return fmt.Errorf("line %d: unterminated %%{ prologue", startLine)
}

func (l *lexer) skipCodeBlock() error {
	startLine := l.line
	depth := 0
	for !l.eof() {
		c := l.peek()
		if c == '/' && l.peekAt(1) == '*' {
			if err := l.skipBlockComment(); err != nil {
				return err
			}
			continue
		}
		if c == '/' && l.peekAt(1) == '/' {
			l.skipLineComment()
			continue
		}
		if c == '"' || c == '\'' {
			if err := l.skipQuoted(c); err != nil {
				return err
			}
			continue
		}
		if c == '{' {
			depth++
			l.advance()
			continue
		}
		if c == '}' {
			depth--
			l.advance()
			if depth == 0 {
				return nil
			}
			continue
		}
		l.advance()
	}
	return fmt.Errorf("line %d: unterminated C action block", startLine)
}

func (l *lexer) readQuoted(quote byte) (string, error) {
	startLine := l.line
	start := l.pos
	l.advance()
	for !l.eof() {
		c := l.advance()
		if c == '\\' {
			if l.eof() {
				return "", fmt.Errorf("line %d: unterminated escape in literal", startLine)
			}
			l.advance()
			continue
		}
		if c == quote {
			raw := l.src[start:l.pos]
			return decodeCLiteral(raw, quote, startLine)
		}
	}
	return "", fmt.Errorf("line %d: unterminated %c literal", startLine, quote)
}

func decodeCLiteral(raw string, quote byte, line int) (string, error) {
	inner := raw[1 : len(raw)-1]
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		if inner[i] != '\\' {
			b.WriteByte(inner[i])
			continue
		}
		i++
		if i >= len(inner) {
			return "", fmt.Errorf("line %d: trailing backslash in literal %s", line, raw)
		}
		switch inner[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case 'f':
			b.WriteByte('\f')
		case 'b':
			b.WriteByte('\b')
		case 'a':
			b.WriteByte('\a')
		case '\\':
			b.WriteByte('\\')
		case '\'':
			b.WriteByte('\'')
		case '"':
			b.WriteByte('"')
		case '?':
			b.WriteByte('?')
		case 'x':
			start := i + 1
			end := start
			for end < len(inner) && end < start+2 && isHexDigit(inner[end]) {
				end++
			}
			if end == start {
				return "", fmt.Errorf("line %d: invalid hex escape in literal %s", line, raw)
			}
			v, err := strconv.ParseUint(inner[start:end], 16, 8)
			if err != nil {
				return "", fmt.Errorf("line %d: invalid hex escape in literal %s: %w", line, raw, err)
			}
			if v > 0x7f {
				return "", fmt.Errorf("line %d: non-ASCII byte literal 0x%02x in %s cannot be represented as a Prosa UTF-8 string literal", line, v, raw)
			}
			b.WriteByte(byte(v))
			i = end - 1
		case '0', '1', '2', '3', '4', '5', '6', '7':
			start := i
			end := start + 1
			for end < len(inner) && end < start+3 && inner[end] >= '0' && inner[end] <= '7' {
				end++
			}
			v, err := strconv.ParseUint(inner[start:end], 8, 16)
			if err != nil || v > 255 {
				return "", fmt.Errorf("line %d: octal escape out of range in literal %s", line, raw)
			}
			if v > 0x7f {
				return "", fmt.Errorf("line %d: non-ASCII byte literal 0x%02x in %s cannot be represented as a Prosa UTF-8 string literal", line, v, raw)
			}
			b.WriteByte(byte(v))
			i = end - 1
		default:
			return "", fmt.Errorf("line %d: unsupported escape sequence \\%c in literal %s", line, inner[i], raw)
		}
	}
	if quote == '\'' && b.Len() == 0 {
		return "", fmt.Errorf("line %d: empty character literal", line)
	}
	out := b.String()
	if !utf8.ValidString(out) {
		return "", fmt.Errorf("line %d: literal %s is not valid UTF-8", line, raw)
	}
	return out, nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '.' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '-'
}

func (l *lexer) skipWSAndComments() error {
	for !l.eof() {
		c := l.peek()
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			l.advance()
			continue
		}
		if c == '/' && l.peekAt(1) == '*' {
			if err := l.skipBlockComment(); err != nil {
				return err
			}
			continue
		}
		if c == '/' && l.peekAt(1) == '/' {
			l.skipLineComment()
			continue
		}
		break
	}
	return nil
}

func (l *lexer) next(inRules bool) (token, error) {
	for !l.eof() {
		if err := l.skipWSAndComments(); err != nil {
			return token{}, err
		}
		if l.eof() {
			break
		}
		c := l.peek()
		if c == '%' && l.peekAt(1) == '{' && !inRules {
			if err := l.skipPrologue(); err != nil {
				return token{}, err
			}
			continue
		}
		if c == '{' {
			if err := l.skipCodeBlock(); err != nil {
				return token{}, err
			}
			continue
		}
		line := l.line
		if c == '%' && l.peekAt(1) == '%' {
			l.advance()
			l.advance()
			return token{kind: tokSep, text: "%%", line: line}, nil
		}
		if c == '%' {
			start := l.pos
			l.advance()
			for !l.eof() && isIdentPart(l.peek()) {
				l.advance()
			}
			return token{kind: tokDirective, text: l.src[start:l.pos], line: line}, nil
		}
		if c == '<' {
			start := l.pos
			startLine := l.line
			l.advance()
			for !l.eof() && l.peek() != '>' && l.peek() != '\n' && l.peek() != '\r' {
				l.advance()
			}
			if !l.eof() && l.peek() == '>' {
				l.advance()
				if !inRules {
					return token{kind: tokTypeTag, text: l.src[start+1 : l.pos-1], line: startLine}, nil
				}
				// In Bison rules, a typed midrule action `<type>{ ... }` attaches a
				// semantic type tag to a C action block; skip both together.
				savedPos, savedLine := l.pos, l.line
				if err := l.skipWSAndComments(); err != nil {
					return token{}, err
				}
				if !l.eof() && l.peek() == '{' {
					if err := l.skipCodeBlock(); err != nil {
						return token{}, err
					}
					continue
				}
				l.pos, l.line = savedPos, savedLine
				return token{kind: tokOther, text: l.src[start:l.pos], line: startLine}, nil
			}
			return token{kind: tokOther, text: l.src[start:l.pos], line: startLine}, nil
		}
		if c == '\'' {
			val, err := l.readQuoted('\'')
			if err != nil {
				return token{}, err
			}
			return token{kind: tokCharLit, text: val, line: line}, nil
		}
		if c == '"' {
			val, err := l.readQuoted('"')
			if err != nil {
				return token{}, err
			}
			return token{kind: tokStringLit, text: val, line: line}, nil
		}
		if c == ':' {
			l.advance()
			return token{kind: tokColon, text: ":", line: line}, nil
		}
		if c == '|' {
			l.advance()
			return token{kind: tokPipe, text: "|", line: line}, nil
		}
		if c == ';' {
			l.advance()
			return token{kind: tokSemi, text: ";", line: line}, nil
		}
		if isIdentStart(c) {
			start := l.pos
			l.advance()
			for !l.eof() && isIdentPart(l.peek()) {
				l.advance()
			}
			return token{kind: tokIdent, text: l.src[start:l.pos], line: line}, nil
		}
		if c >= '0' && c <= '9' {
			start := l.pos
			for !l.eof() && l.peek() >= '0' && l.peek() <= '9' {
				l.advance()
			}
			return token{kind: tokNumber, text: l.src[start:l.pos], line: line}, nil
		}
		l.advance()
		return token{kind: tokOther, text: string(c), line: line}, nil
	}
	return token{kind: tokEOF, line: l.line}, nil
}

// Parse parses a Bison/Yacc (.y) grammar source string.
func Parse(input string) (*Grammar, error) {
	lx := &lexer{src: input, line: 1}
	g := &Grammar{
		ByName: map[string]*Production{},
	}

	// Section 1: declarations until the first %%.
	var declTokens []token
	foundRulesSep := false
	for {
		tok, err := lx.next(false)
		if err != nil {
			return nil, err
		}
		if tok.kind == tokEOF {
			return nil, fmt.Errorf("missing '%%%%' rules section delimiter")
		}
		if tok.kind == tokSep {
			foundRulesSep = true
			break
		}
		declTokens = append(declTokens, tok)
	}
	if !foundRulesSep {
		return nil, fmt.Errorf("missing '%%%%' rules section delimiter")
	}

	if err := parseDeclarations(g, declTokens); err != nil {
		return nil, err
	}

	// Section 2: grammar productions until second %% or EOF.
	var ruleTokens []token
	for {
		tok, err := lx.next(true)
		if err != nil {
			return nil, err
		}
		if tok.kind == tokEOF || tok.kind == tokSep {
			break
		}
		ruleTokens = append(ruleTokens, tok)
	}

	if err := parseRules(g, ruleTokens); err != nil {
		return nil, err
	}
	if len(g.Productions) == 0 {
		return nil, fmt.Errorf("grammar contains no productions")
	}
	return g, nil
}

func parseDeclarations(g *Grammar, toks []token) error {
	if g.TokenAliases == nil {
		g.TokenAliases = map[string]Symbol{}
	}
	bindAlias := func(alias string, sym Symbol, line int) error {
		if prev, ok := g.TokenAliases[alias]; ok && prev != sym {
			return fmt.Errorf("line %d: token alias %q already bound to %s", line, alias, prev.Name)
		}
		g.TokenAliases[alias] = sym
		return nil
	}
	type pendingPrecAlias struct {
		tierIdx int
		symIdx  int
		alias   string
		dir     string
		line    int
	}
	var pendingPrecAliases []pendingPrecAlias
	declaredTok := map[string]bool{}
	for i := 0; i < len(toks); {
		tok := toks[i]
		if tok.kind != tokDirective {
			i++
			continue
		}
		dir := tok.text
		dirLine := tok.line
		i++
		switch dir {
		case "%token", "%term":
			typeTag := ""
			if i < len(toks) && toks[i].kind == tokTypeTag {
				typeTag = toks[i].text
				i++
			}
			for i < len(toks) && toks[i].kind != tokDirective {
				if toks[i].kind == tokTypeTag {
					typeTag = toks[i].text
					i++
					continue
				}
				if toks[i].kind == tokIdent {
					name := toks[i].text
					line := toks[i].line
					alias := ""
					i++
					// Optional numeric token code and/or string alias in Bison.
					if i < len(toks) && toks[i].kind == tokNumber {
						i++
					}
					if i < len(toks) && toks[i].kind == tokStringLit {
						alias = toks[i].text
						if err := bindAlias(alias, Symbol{Name: name}, toks[i].line); err != nil {
							return err
						}
						i++
					}
					g.Tokens = append(g.Tokens, TokenDecl{Name: name, Type: typeTag, Alias: alias, Line: line})
					declaredTok[name] = true
					continue
				}
				if toks[i].kind == tokCharLit {
					name := toks[i].text
					line := toks[i].line
					alias := ""
					i++
					if i < len(toks) && toks[i].kind == tokNumber {
						i++
					}
					if i < len(toks) && toks[i].kind == tokStringLit {
						alias = toks[i].text
						if err := bindAlias(alias, Symbol{Name: name, IsLiteral: true}, toks[i].line); err != nil {
							return err
						}
						i++
					}
					g.Tokens = append(g.Tokens, TokenDecl{Name: name, Type: typeTag, Alias: alias, IsLiteral: true, Line: line})
					declaredTok["'"+name+"'"] = true
					continue
				}
				i++
			}
		case "%precedence":
			// Bison %precedence declares terminal symbols with precedence but no
			// associativity. Like %left/%right/%nonassoc, every symbol on the
			// line is a distinct terminal (a quoted string is never an alias for
			// the preceding symbol). Record newly introduced named/char symbols
			// in g.Tokens so downstream validation recognizes them as declared
			// upstream terminals without adding synthetic associativity tiers to
			// g.Precedence, and validate any quoted terminal against %token aliases.
			typeTag := ""
			if i < len(toks) && toks[i].kind == tokTypeTag {
				typeTag = toks[i].text
				i++
			}
			for i < len(toks) && toks[i].kind != tokDirective {
				switch toks[i].kind {
				case tokTypeTag:
					typeTag = toks[i].text
				case tokIdent:
					name := toks[i].text
					if !declaredTok[name] {
						g.Tokens = append(g.Tokens, TokenDecl{Name: name, Type: typeTag, Line: toks[i].line})
						declaredTok[name] = true
					}
				case tokCharLit:
					name := toks[i].text
					if !declaredTok["'"+name+"'"] {
						g.Tokens = append(g.Tokens, TokenDecl{Name: name, Type: typeTag, IsLiteral: true, Line: toks[i].line})
						declaredTok["'"+name+"'"] = true
					}
				case tokStringLit:
					pendingPrecAliases = append(pendingPrecAliases, pendingPrecAlias{
						tierIdx: -1,
						symIdx:  -1,
						alias:   toks[i].text,
						dir:     dir,
						line:    toks[i].line,
					})
				}
				i++
			}
		case "%left", "%right", "%nonassoc":
			assoc := PrecLeft
			if dir == "%right" {
				assoc = PrecRight
			} else if dir == "%nonassoc" {
				assoc = PrecNonAssoc
			}
			// Optional type tag.
			if i < len(toks) && toks[i].kind == tokTypeTag {
				i++
			}
			var syms []Symbol
			for i < len(toks) && toks[i].kind != tokDirective {
				switch toks[i].kind {
				case tokIdent:
					syms = append(syms, Symbol{Name: toks[i].text})
				case tokCharLit:
					syms = append(syms, Symbol{Name: toks[i].text, IsLiteral: true})
				case tokStringLit:
					pendingPrecAliases = append(pendingPrecAliases, pendingPrecAlias{
						tierIdx: len(g.Precedence),
						symIdx:  len(syms),
						alias:   toks[i].text,
						dir:     dir,
						line:    toks[i].line,
					})
					syms = append(syms, Symbol{Name: toks[i].text})
				}
				i++
			}
			if len(syms) > 0 {
				g.Precedence = append(g.Precedence, PrecTier{
					Level:   len(g.Precedence) + 1,
					Assoc:   assoc,
					Symbols: syms,
					Line:    dirLine,
				})
			}
		case "%start":
			if i < len(toks) && toks[i].kind == tokIdent {
				g.Start = toks[i].text
				i++
			}
		default:
			// Skip unrecognized declaration directives until the next directive.
			for i < len(toks) && toks[i].kind != tokDirective {
				i++
			}
		}
	}
	for _, p := range pendingPrecAliases {
		mapped, ok := g.TokenAliases[p.alias]
		if !ok {
			return fmt.Errorf("line %d: unsupported standalone quoted terminal %q in %s (declare a named %%token alias instead)", p.line, p.alias, p.dir)
		}
		if p.tierIdx >= 0 {
			g.Precedence[p.tierIdx].Symbols[p.symIdx] = mapped
		}
	}
	return nil
}

func parseRules(g *Grammar, toks []token) error {
	i := 0
	for i < len(toks) {
		if toks[i].kind == tokSemi {
			i++
			continue
		}
		if toks[i].kind != tokIdent {
			return fmt.Errorf("line %d: expected production name, got %q", toks[i].line, toks[i].text)
		}
		lhs := toks[i].text
		lhsLine := toks[i].line
		i++
		if i >= len(toks) || toks[i].kind != tokColon {
			got := "EOF"
			if i < len(toks) {
				got = strconv.Quote(toks[i].text)
			}
			return fmt.Errorf("line %d: expected ':' after production %s, got %s", lhsLine, lhs, got)
		}
		colonLine := toks[i].line
		i++

		prod := g.ByName[lhs]
		if prod == nil {
			prod = &Production{Name: lhs, Line: lhsLine}
			g.ByName[lhs] = prod
			g.Productions = append(g.Productions, prod)
		}

		cur := Alternative{Line: colonLine}
		haveFirstSym := false
		flushAlt := func() {
			prod.Alternatives = append(prod.Alternatives, cur)
		}

		for i < len(toks) {
			t := toks[i]
			if t.kind == tokSemi {
				flushAlt()
				i++
				break
			}
			// Handle Yacc-style missing semicolon before next `lhs :`.
			if t.kind == tokIdent && i+1 < len(toks) && toks[i+1].kind == tokColon {
				flushAlt()
				break
			}
			if t.kind == tokPipe {
				flushAlt()
				cur = Alternative{Line: t.line}
				haveFirstSym = false
				i++
				continue
			}
			if t.kind == tokDirective {
				switch t.text {
				case "%prec":
					i++
					if i >= len(toks) {
						return fmt.Errorf("line %d: %%prec missing symbol", t.line)
					}
					switch toks[i].kind {
					case tokIdent:
						cur.Prec = toks[i].text
					case tokCharLit:
						cur.Prec = "'" + toks[i].text + "'"
					case tokStringLit:
						mapped, ok := g.TokenAliases[toks[i].text]
						if !ok {
							return fmt.Errorf("line %d: undeclared string token alias %q in %%prec", toks[i].line, toks[i].text)
						}
						if mapped.IsLiteral {
							cur.Prec = "'" + mapped.Name + "'"
						} else {
							cur.Prec = mapped.Name
						}
					default:
						return fmt.Errorf("line %d: invalid %%prec target %q", toks[i].line, toks[i].text)
					}
					if !haveFirstSym {
						cur.Line = t.line
						haveFirstSym = true
					}
					i++
					continue
				case "%empty":
					if !haveFirstSym {
						cur.Line = t.line
						haveFirstSym = true
					}
					i++
					continue
				default:
					// Ignore other rule-level directives like %dprec / %merge.
					i++
					continue
				}
			}
			switch t.kind {
			case tokIdent:
				if !haveFirstSym {
					cur.Line = t.line
					haveFirstSym = true
				}
				cur.Symbols = append(cur.Symbols, Symbol{Name: t.text})
			case tokCharLit:
				if !haveFirstSym {
					cur.Line = t.line
					haveFirstSym = true
				}
				cur.Symbols = append(cur.Symbols, Symbol{Name: t.text, IsLiteral: true})
			case tokStringLit:
				mapped, ok := g.TokenAliases[t.text]
				if !ok {
					return fmt.Errorf("line %d: undeclared string token alias %q", t.line, t.text)
				}
				if !haveFirstSym {
					cur.Line = t.line
					haveFirstSym = true
				}
				cur.Symbols = append(cur.Symbols, mapped)
			default:
				return fmt.Errorf("line %d: unexpected token %q in production %s", t.line, t.text, lhs)
			}
			i++
		}
		if i >= len(toks) && (len(toks) == 0 || toks[len(toks)-1].kind != tokSemi) {
			// Final rule ended at EOF without trailing semicolon.
			flushAlt()
		}
	}
	return nil
}
