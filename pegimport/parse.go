package pegimport

import (
	"fmt"
	"strconv"
	"strings"
)

type tokKind int

const (
	tokEOF tokKind = iota
	tokNewline
	tokIdent
	tokSingleLit
	tokDoubleLit
	tokColon
	tokPipe
	tokSlash
	tokLParen
	tokRParen
	tokLBrack
	tokRBrack
	tokQMark
	tokStar
	tokPlus
	tokDot
	tokAmp
	tokAmpAmp
	tokBang
	tokTilde
	tokEq
	tokAction // stripped { ... } block
	tokOther  // punctuation permitted only inside balanced [...] type annotations
)

type lexToken struct {
	kind    tokKind
	text    string
	line    int
	col     int // 1-based column (1 means column 0 / unindented)
	hasRaw  bool
	rawType string // balanced [...] content if needed
}

// Parse parses a PEP 617-style PEG .gram source into a Grammar AST.
func Parse(src string) (*Grammar, error) {
	// Normalize CRLF and bare CR to LF while preserving exact 1-based line numbers.
	norm := normalizeNewlines(src)

	g := &Grammar{
		ByName: map[string]*Rule{},
	}

	toks, err := lexGram(norm, g)
	if err != nil {
		return nil, err
	}

	p := &pegParser{
		toks: toks,
		g:    g,
	}
	if err := p.parseGrammar(); err != nil {
		return nil, err
	}
	return g, nil
}

func normalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			b.WriteByte('\n')
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func classifyStringPrefix(ident string) (raw bool, supported bool, isPrefix bool) {
	switch strings.ToLower(ident) {
	case "r":
		return true, true, true
	case "u":
		return false, true, true
	case "b", "f", "t", "rb", "br", "rf", "fr", "rt", "tr", "ur", "ru":
		return false, false, true
	default:
		return false, false, false
	}
}

func isInterpolatedStringPrefix(ident string) bool {
	switch strings.ToLower(ident) {
	case "f", "rf", "fr", "t", "rt", "tr":
		return true
	default:
		return false
	}
}

// lexGram tokenizes normalized .gram input, skipping # comments, recording
// top-level @directives, and collapsing balanced { ... } action blocks into
// tokAction tokens.
func lexGram(src string, g *Grammar) ([]lexToken, error) {
	var out []lexToken
	n := len(src)
	i := 0
	line := 1
	lineStart := 0

	advance := func() byte {
		c := src[i]
		i++
		if c == '\n' {
			line++
			lineStart = i
		}
		return c
	}

	scanStringLit := func(raw bool, startLine, col int) (lexToken, error) {
		q := src[i]
		triple := i+2 < n && src[i+1] == q && src[i+2] == q
		if triple {
			advance()
			advance()
			advance()
		} else {
			advance()
		}
		var val strings.Builder
		closed := false
		for i < n {
			ch := src[i]
			if !triple && ch == '\n' {
				return lexToken{}, fmt.Errorf("line %d: unterminated string literal", startLine)
			}
			if ch == '\\' {
				if raw {
					val.WriteByte(advance())
					if i >= n {
						return lexToken{}, fmt.Errorf("line %d: unterminated escape in string literal", startLine)
					}
					val.WriteByte(advance())
					continue
				}
				advance()
				if i >= n {
					return lexToken{}, fmt.Errorf("line %d: unterminated escape in string literal", startLine)
				}
				esc := advance()
				switch esc {
				case '\n':
					// Line continuation: drop backslash and newline.
				case 'a':
					val.WriteByte('\a')
				case 'b':
					val.WriteByte('\b')
				case 'f':
					val.WriteByte('\f')
				case 'n':
					val.WriteByte('\n')
				case 'r':
					val.WriteByte('\r')
				case 't':
					val.WriteByte('\t')
				case 'v':
					val.WriteByte('\v')
				case '\\':
					val.WriteByte('\\')
				case '\'':
					val.WriteByte('\'')
				case '"':
					val.WriteByte('"')
				case '0', '1', '2', '3', '4', '5', '6', '7':
					oct := uint64(esc - '0')
					for digits := 1; digits < 3 && i < n && src[i] >= '0' && src[i] <= '7'; digits++ {
						oct = oct*8 + uint64(advance()-'0')
					}
					if oct > 0xFF {
						return lexToken{}, fmt.Errorf("line %d: octal escape out of range in string literal", startLine)
					}
					val.WriteRune(rune(oct))
				case 'x':
					if i+2 > n {
						return lexToken{}, fmt.Errorf("line %d: short \\x escape in string literal", startLine)
					}
					hexStr := src[i : i+2]
					v, err := strconv.ParseUint(hexStr, 16, 8)
					if err != nil {
						return lexToken{}, fmt.Errorf("line %d: invalid \\x%s escape in string literal", startLine, hexStr)
					}
					advance()
					advance()
					val.WriteRune(rune(v))
				case 'u':
					if i+4 > n {
						return lexToken{}, fmt.Errorf("line %d: short \\u escape in string literal", startLine)
					}
					hexStr := src[i : i+4]
					v, err := strconv.ParseUint(hexStr, 16, 32)
					if err != nil || (v >= 0xD800 && v <= 0xDFFF) {
						return lexToken{}, fmt.Errorf("line %d: invalid \\u%s escape in string literal", startLine, hexStr)
					}
					for k := 0; k < 4; k++ {
						advance()
					}
					val.WriteRune(rune(v))
				case 'U':
					if i+8 > n {
						return lexToken{}, fmt.Errorf("line %d: short \\U escape in string literal", startLine)
					}
					hexStr := src[i : i+8]
					v, err := strconv.ParseUint(hexStr, 16, 32)
					if err != nil || v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
						return lexToken{}, fmt.Errorf("line %d: invalid \\U%s escape in string literal", startLine, hexStr)
					}
					for k := 0; k < 8; k++ {
						advance()
					}
					val.WriteRune(rune(v))
				default:
					return lexToken{}, fmt.Errorf("line %d: unsupported escape sequence \\%c in string literal", startLine, esc)
				}
				continue
			}
			if triple {
				if i+2 < n && src[i] == q && src[i+1] == q && src[i+2] == q {
					advance()
					advance()
					advance()
					closed = true
					break
				}
			} else if ch == q {
				advance()
				closed = true
				break
			}
			val.WriteByte(advance())
		}
		if !closed {
			return lexToken{}, fmt.Errorf("line %d: unterminated string literal", startLine)
		}
		kind := tokSingleLit
		if q == '"' {
			kind = tokDoubleLit
		}
		return lexToken{kind: kind, text: val.String(), line: startLine, col: col}, nil
	}

	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' {
			advance()
			continue
		}
		if c == '\n' {
			ln := line
			advance()
			out = append(out, lexToken{kind: tokNewline, text: "\n", line: ln, col: 1})
			continue
		}
		if c == '#' {
			for i < n && src[i] != '\n' {
				advance()
			}
			continue
		}
		col := i - lineStart + 1
		startLine := line

		// Top-level @directive at column 1 (skip cleanly and record metadata).
		if c == '@' && col == 1 {
			dirStart := i
			advance() // '@'
			nameStart := i
			for i < n && isIdentPart(src[i]) {
				advance()
			}
			dirName := src[nameStart:i]
			if dirName == "" {
				return nil, fmt.Errorf("line %d: empty @directive name", startLine)
			}
			// Skip horizontal whitespace after directive name.
			for i < n && (src[i] == ' ' || src[i] == '\t') {
				advance()
			}
			// Handle triple-quoted multiline directive body '''...''' or """...""".
			if i+2 < n && ((src[i] == '\'' && src[i+1] == '\'' && src[i+2] == '\'') || (src[i] == '"' && src[i+1] == '"' && src[i+2] == '"')) {
				q := src[i]
				advance()
				advance()
				advance()
				closed := false
				for i < n {
					if src[i] == '\\' && i+1 < n {
						advance()
						advance()
						continue
					}
					if i+2 < n && src[i] == q && src[i+1] == q && src[i+2] == q {
						advance()
						advance()
						advance()
						closed = true
						break
					}
					advance()
				}
				if !closed {
					return nil, fmt.Errorf("line %d: unterminated triple-quoted @%s directive", startLine, dirName)
				}
				// Consume rest of line (optional whitespace/comment).
				for i < n && src[i] != '\n' {
					advance()
				}
			} else {
				for i < n && src[i] != '\n' {
					advance()
				}
			}
			raw := strings.TrimSpace(src[dirStart:i])
			g.Directives = append(g.Directives, Directive{
				Name: dirName,
				Raw:  raw,
				Line: startLine,
			})
			continue
		}

		// Semantic action block { ... } with balanced braces, strings (including
		// triple-quoted and nested interpolated strings), and comments.
		if c == '{' {
			skipActionString := func(q byte, triple bool) error {
				if triple {
					closed := false
					for i < n {
						if src[i] == '\\' && i+1 < n {
							advance()
							advance()
							continue
						}
						if i+2 < n && src[i] == q && src[i+1] == q && src[i+2] == q {
							advance()
							advance()
							advance()
							closed = true
							break
						}
						advance()
					}
					if !closed {
						return fmt.Errorf("line %d: unterminated triple-quoted string in semantic action block", startLine)
					}
					return nil
				}
				closed := false
				for i < n {
					sc := advance()
					if sc == '\\' && i < n {
						advance()
						continue
					}
					if sc == q {
						closed = true
						break
					}
				}
				if !closed {
					return fmt.Errorf("line %d: unterminated string in semantic action block", startLine)
				}
				return nil
			}

			var skipInterpolatedString func(q byte, triple bool) error
			var skipInterpolationExpr func(outerTriple bool) error

			skipInterpolationExpr = func(outerTriple bool) error {
				paren, brack, brace := 0, 0, 0
				for i < n {
					ch := src[i]
					if isIdentStart(ch) {
						idStart := i
						for i < n && isIdentPart(src[i]) {
							advance()
						}
						ident := src[idStart:i]
						if i < n && (src[i] == '\'' || src[i] == '"') && isInterpolatedStringPrefix(ident) {
							q := src[i]
							triple := i+2 < n && src[i+1] == q && src[i+2] == q
							if triple {
								advance()
								advance()
								advance()
							} else {
								advance()
							}
							if err := skipInterpolatedString(q, triple); err != nil {
								return err
							}
						}
						continue
					}
					if ch == '"' || ch == '\'' {
						q := ch
						triple := i+2 < n && src[i+1] == q && src[i+2] == q
						if triple {
							advance()
							advance()
							advance()
						} else {
							advance()
						}
						if err := skipActionString(q, triple); err != nil {
							return err
						}
						continue
					}
					if ch == '#' {
						for i < n && src[i] != '\n' {
							advance()
						}
						continue
					}
					if ch == '(' {
						paren++
						advance()
						continue
					}
					if ch == ')' {
						if paren > 0 {
							paren--
						}
						advance()
						continue
					}
					if ch == '[' {
						brack++
						advance()
						continue
					}
					if ch == ']' {
						if brack > 0 {
							brack--
						}
						advance()
						continue
					}
					if ch == '{' {
						brace++
						advance()
						continue
					}
					if ch == '}' {
						advance()
						if brace == 0 && paren == 0 && brack == 0 {
							return nil
						}
						if brace > 0 {
							brace--
						}
						continue
					}
					if ch == ':' && paren == 0 && brack == 0 && brace == 0 {
						advance()
						// Format specifier extends to matching '}' (allowing nested '{...}').
						for i < n {
							fch := src[i]
							if !outerTriple && fch == '\n' {
								return fmt.Errorf("line %d: unterminated format specifier in interpolated string inside semantic action block", startLine)
							}
							if fch == '\\' && i+1 < n {
								next := src[i+1]
								if next == '\\' || next == '\'' || next == '"' || next == '\n' {
									advance()
									advance()
									continue
								}
								advance()
								continue
							}
							if fch == '{' {
								advance()
								if err := skipInterpolationExpr(outerTriple); err != nil {
									return err
								}
								continue
							}
							if fch == '}' {
								advance()
								return nil
							}
							advance()
						}
						return fmt.Errorf("line %d: unterminated format specifier in interpolated string inside semantic action block", startLine)
					}
					advance()
				}
				return fmt.Errorf("line %d: unterminated interpolation expression in semantic action block", startLine)
			}

			skipInterpolatedString = func(q byte, triple bool) error {
				for i < n {
					ch := src[i]
					if !triple && ch == '\n' {
						return fmt.Errorf("line %d: unterminated interpolated string in semantic action block", startLine)
					}
					if ch == '\\' {
						advance()
						if i < n && (src[i] == '\\' || src[i] == '\'' || src[i] == '"' || src[i] == '\n') {
							advance()
						}
						continue
					}
					if triple {
						if i+2 < n && src[i] == q && src[i+1] == q && src[i+2] == q {
							advance()
							advance()
							advance()
							return nil
						}
					} else if ch == q {
						advance()
						return nil
					}
					if ch == '{' {
						if i+1 < n && src[i+1] == '{' {
							advance()
							advance()
							continue
						}
						advance()
						if err := skipInterpolationExpr(triple); err != nil {
							return err
						}
						continue
					}
					if ch == '}' {
						if i+1 < n && src[i+1] == '}' {
							advance()
							advance()
							continue
						}
						return fmt.Errorf("line %d: unmatched '}' in interpolated string inside semantic action block", startLine)
					}
					advance()
				}
				return fmt.Errorf("line %d: unterminated interpolated string in semantic action block", startLine)
			}

			advance()
			depth := 1
			for i < n && depth > 0 {
				ch := src[i]
				if isIdentStart(ch) {
					idStart := i
					for i < n && isIdentPart(src[i]) {
						advance()
					}
					ident := src[idStart:i]
					if i < n && (src[i] == '\'' || src[i] == '"') && isInterpolatedStringPrefix(ident) {
						q := src[i]
						triple := i+2 < n && src[i+1] == q && src[i+2] == q
						if triple {
							advance()
							advance()
							advance()
						} else {
							advance()
						}
						if err := skipInterpolatedString(q, triple); err != nil {
							return nil, err
						}
					}
					continue
				}
				if ch == '"' || ch == '\'' {
					q := ch
					triple := i+2 < n && src[i+1] == q && src[i+2] == q
					if triple {
						advance()
						advance()
						advance()
					} else {
						advance()
					}
					if err := skipActionString(q, triple); err != nil {
						return nil, err
					}
					continue
				}
				if ch == '/' && i+1 < n && src[i+1] == '*' {
					advance()
					advance()
					closed := false
					for i < n {
						if src[i] == '*' && i+1 < n && src[i+1] == '/' {
							advance()
							advance()
							closed = true
							break
						}
						advance()
					}
					if !closed {
						return nil, fmt.Errorf("line %d: unterminated comment in semantic action block", startLine)
					}
					continue
				}
				if ch == '#' {
					for i < n && src[i] != '\n' {
						advance()
					}
					continue
				}
				if ch == '{' {
					depth++
					advance()
					continue
				}
				if ch == '}' {
					depth--
					advance()
					continue
				}
				advance()
			}
			if depth != 0 {
				return nil, fmt.Errorf("line %d: unterminated semantic action block '{'", startLine)
			}
			g.StrippedActions++
			out = append(out, lexToken{kind: tokAction, text: "{}", line: startLine, col: col})
			continue
		}

		// Single-quoted, double-quoted, or triple-quoted string literals.
		if c == '\'' || c == '"' {
			tok, err := scanStringLit(false, startLine, col)
			if err != nil {
				return nil, err
			}
			out = append(out, tok)
			continue
		}

		if isIdentStart(c) {
			start := i
			for i < n && isIdentPart(src[i]) {
				advance()
			}
			ident := src[start:i]
			if i < n && (src[i] == '\'' || src[i] == '"') {
				if raw, supported, isPrefix := classifyStringPrefix(ident); isPrefix {
					if !supported {
						return nil, fmt.Errorf("line %d: unsupported string literal prefix %q", startLine, ident)
					}
					tok, err := scanStringLit(raw, startLine, col)
					if err != nil {
						return nil, err
					}
					out = append(out, tok)
					continue
				}
			}
			out = append(out, lexToken{kind: tokIdent, text: ident, line: startLine, col: col})
			continue
		}

		// Multi-char operators first.
		if c == '&' && i+1 < n && src[i+1] == '&' {
			advance()
			advance()
			out = append(out, lexToken{kind: tokAmpAmp, text: "&&", line: startLine, col: col})
			continue
		}

		advance()
		switch c {
		case ':':
			out = append(out, lexToken{kind: tokColon, text: ":", line: startLine, col: col})
		case '|':
			out = append(out, lexToken{kind: tokPipe, text: "|", line: startLine, col: col})
		case '/':
			out = append(out, lexToken{kind: tokSlash, text: "/", line: startLine, col: col})
		case '(':
			out = append(out, lexToken{kind: tokLParen, text: "(", line: startLine, col: col})
		case ')':
			out = append(out, lexToken{kind: tokRParen, text: ")", line: startLine, col: col})
		case '[':
			out = append(out, lexToken{kind: tokLBrack, text: "[", line: startLine, col: col})
		case ']':
			out = append(out, lexToken{kind: tokRBrack, text: "]", line: startLine, col: col})
		case '?':
			out = append(out, lexToken{kind: tokQMark, text: "?", line: startLine, col: col})
		case '*':
			out = append(out, lexToken{kind: tokStar, text: "*", line: startLine, col: col})
		case '+':
			out = append(out, lexToken{kind: tokPlus, text: "+", line: startLine, col: col})
		case '.':
			out = append(out, lexToken{kind: tokDot, text: ".", line: startLine, col: col})
		case '&':
			out = append(out, lexToken{kind: tokAmp, text: "&", line: startLine, col: col})
		case '!':
			out = append(out, lexToken{kind: tokBang, text: "!", line: startLine, col: col})
		case '~':
			out = append(out, lexToken{kind: tokTilde, text: "~", line: startLine, col: col})
		case '=':
			out = append(out, lexToken{kind: tokEq, text: "=", line: startLine, col: col})
		case ',', '<', '>', '-':
			out = append(out, lexToken{kind: tokOther, text: string(c), line: startLine, col: col})
		default:
			return nil, fmt.Errorf("line %d: unexpected character %q", startLine, c)
		}
	}

	out = append(out, lexToken{kind: tokEOF, line: line, col: 1})
	return out, nil
}

type pegParser struct {
	toks []lexToken
	pos  int
	g    *Grammar
}

func (p *pegParser) peek() lexToken {
	if p.pos >= len(p.toks) {
		return lexToken{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *pegParser) peekAt(offset int) lexToken {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.toks) {
		return lexToken{kind: tokEOF}
	}
	return p.toks[idx]
}

func (p *pegParser) next() lexToken {
	tok := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return tok
}

func (p *pegParser) skipNewlines() {
	for p.peek().kind == tokNewline {
		p.next()
	}
}

// isRuleHeaderAt reports whether the token stream at idx starts a rule header:
// an unindented (col == 1) identifier followed by optional [Type] and/or (memo)
// and then ':'.
func (p *pegParser) isRuleHeaderAt(idx int) bool {
	if idx >= len(p.toks) {
		return false
	}
	t := p.toks[idx]
	if t.kind != tokIdent || t.col != 1 {
		return false
	}
	j := idx + 1
	for j < len(p.toks) {
		cur := p.toks[j]
		if cur.kind == tokColon {
			return true
		}
		if cur.kind == tokLBrack {
			depth := 1
			j++
			for j < len(p.toks) && depth > 0 {
				if p.toks[j].kind == tokLBrack {
					depth++
				} else if p.toks[j].kind == tokRBrack {
					depth--
				} else if p.toks[j].kind == tokEOF {
					return false
				}
				j++
			}
			if depth != 0 {
				return false
			}
			continue
		}
		if cur.kind == tokLParen {
			depth := 1
			j++
			for j < len(p.toks) && depth > 0 {
				if p.toks[j].kind == tokLParen {
					depth++
				} else if p.toks[j].kind == tokRParen {
					depth--
				} else if p.toks[j].kind == tokEOF {
					return false
				}
				j++
			}
			if depth != 0 {
				return false
			}
			continue
		}
		return false
	}
	return false
}

func (p *pegParser) parseGrammar() error {
	p.skipNewlines()
	for p.peek().kind != tokEOF {
		if err := p.parseRule(); err != nil {
			return err
		}
		p.skipNewlines()
	}
	return nil
}

func (p *pegParser) parseRule() error {
	nameTok := p.peek()
	if nameTok.kind != tokIdent || nameTok.col != 1 {
		return fmt.Errorf("line %d: expected rule name at start of line, got %q", nameTok.line, nameTok.text)
	}
	p.next()

	rule := &Rule{
		Name: nameTok.text,
		Line: nameTok.line,
	}

	// Parse optional [TypeAnnotation] and (memo) modifiers before ':'.
	for {
		cur := p.peek()
		if cur.kind == tokColon {
			p.next()
			break
		}
		if cur.kind == tokLBrack {
			ann, err := p.consumeBalancedBrackets()
			if err != nil {
				return err
			}
			rule.TypeAnnotation = ann
			continue
		}
		if cur.kind == tokLParen {
			p.next()
			var parts []string
			for p.peek().kind != tokRParen && p.peek().kind != tokEOF {
				parts = append(parts, p.next().text)
			}
			if p.peek().kind != tokRParen {
				return fmt.Errorf("line %d: unterminated rule modifier '(' in rule %s", cur.line, rule.Name)
			}
			p.next()
			if strings.Join(parts, "") == "memo" {
				rule.Memo = true
			}
			continue
		}
		return fmt.Errorf("line %d: expected ':' in header of rule %s, got %q", cur.line, rule.Name, cur.text)
	}

	// Parse inline alternative(s) on the header line if present.
	if p.peek().kind != tokNewline && p.peek().kind != tokEOF {
		if p.peek().kind == tokPipe {
			p.next()
		}
		alts, err := p.parseTopLevelAlts()
		if err != nil {
			return fmt.Errorf("rule %s: %w", rule.Name, err)
		}
		rule.Alternatives = append(rule.Alternatives, alts...)
	}

	// Parse subsequent indented alternative lines until EOF or next column-1 rule header.
	for {
		p.skipNewlines()
		cur := p.peek()
		if cur.kind == tokEOF || p.isRuleHeaderAt(p.pos) {
			break
		}
		if cur.kind == tokPipe || cur.kind == tokSlash {
			p.next()
			alts, err := p.parseTopLevelAlts()
			if err != nil {
				return fmt.Errorf("rule %s: %w", rule.Name, err)
			}
			rule.Alternatives = append(rule.Alternatives, alts...)
			continue
		}
		// Indented alternative without leading '|' (allowed in PEP 617 on first body line).
		if cur.col > 1 {
			alts, err := p.parseTopLevelAlts()
			if err != nil {
				return fmt.Errorf("rule %s: %w", rule.Name, err)
			}
			rule.Alternatives = append(rule.Alternatives, alts...)
			continue
		}
		return fmt.Errorf("line %d: unexpected token %q in rule %s", cur.line, cur.text, rule.Name)
	}

	if len(rule.Alternatives) == 0 {
		return fmt.Errorf("line %d: rule %s has no alternatives", rule.Line, rule.Name)
	}
	if _, dup := p.g.ByName[rule.Name]; dup {
		return fmt.Errorf("line %d: duplicate rule %q", rule.Line, rule.Name)
	}
	p.g.Rules = append(p.g.Rules, rule)
	p.g.ByName[rule.Name] = rule
	return nil
}

// consumeBalancedBrackets consumes `[ ... ]` and returns the inner text.
func (p *pegParser) consumeBalancedBrackets() (string, error) {
	open := p.next()
	depth := 1
	var parts []string
	for p.peek().kind != tokEOF && depth > 0 {
		t := p.next()
		if t.kind == tokLBrack {
			depth++
			parts = append(parts, t.text)
		} else if t.kind == tokRBrack {
			depth--
			if depth > 0 {
				parts = append(parts, t.text)
			}
		} else if t.kind != tokNewline {
			parts = append(parts, t.text)
		}
	}
	if depth != 0 {
		return "", fmt.Errorf("line %d: unterminated '['", open.line)
	}
	return strings.Join(parts, ""), nil
}

// parseTopLevelAlts parses one or more top-level alternatives separated by '|' or '/'
// until newline, EOF, or next rule header. A trailing semantic action `{ ... }`
// terminates the current alternative.
func (p *pegParser) parseTopLevelAlts() ([]*Alternative, error) {
	var alts []*Alternative
	for {
		// Allow indented continuation across newlines only if the next non-newline
		// token is not EOF, not a rule header, and not a new '|' alternative.
		if p.peek().kind == tokNewline || p.peek().kind == tokEOF {
			break
		}
		startLine := p.peek().line
		seq, hasAction, err := p.parseTopLevelSeq()
		if err != nil {
			return nil, err
		}
		if seq == nil {
			return nil, fmt.Errorf("line %d: empty alternative", startLine)
		}
		alts = append(alts, &Alternative{
			Expr:      seq,
			HasAction: hasAction,
			Line:      startLine,
		})
		if p.peek().kind == tokPipe || p.peek().kind == tokSlash {
			p.next()
			// Allow a multiline trailing '|' before newline? Handle cleanly if next is newline.
			if p.peek().kind == tokNewline {
				break
			}
			continue
		}
		break
	}
	return alts, nil
}

// parseTopLevelSeq parses one top-level alternative sequence (up to top-level
// '|', '/', newline, or EOF), allowing indented continuation lines that do not
// begin with '|' or a column-1 rule header.
func (p *pegParser) parseTopLevelSeq() (*Expr, bool, error) {
	var items []*Expr
	hasAction := false
	startLine := p.peek().line

	for {
		cur := p.peek()
		if cur.kind == tokEOF || cur.kind == tokPipe || cur.kind == tokSlash {
			break
		}
		if cur.kind == tokNewline {
			// Peek past newlines to see if this alternative continues on an indented line
			// without a leading '|' or '/' (and only if we haven't already seen a trailing action).
			save := p.pos
			p.skipNewlines()
			nxt := p.peek()
			if !hasAction && nxt.kind != tokEOF && nxt.kind != tokPipe && nxt.kind != tokSlash && !p.isRuleHeaderAt(p.pos) && nxt.col > 1 {
				// Indented continuation of the same alternative!
				// Wait: if the previous line ended with a complete alternative and the next
				// indented line is a standalone action `{ ... }`, attach it and continue.
				continue
			}
			p.pos = save
			break
		}
		if cur.kind == tokAction {
			p.next()
			hasAction = true
			continue
		}
		item, err := p.parseItem(false)
		if err != nil {
			return nil, false, err
		}
		items = append(items, item)
	}

	if len(items) == 0 {
		return nil, hasAction, nil
	}
	if len(items) == 1 {
		return items[0], hasAction, nil
	}
	return &Expr{Kind: ExprSequence, Items: items, Line: startLine}, hasAction, nil
}

// parseGroupExpr parses an expression inside (...) or [...], allowing newlines
// freely and supporting '|' / '/' ordered choice.
func (p *pegParser) parseGroupExpr(stopKind tokKind) (*Expr, error) {
	p.skipNewlines()
	startLine := p.peek().line
	var arms []*Expr
	for {
		p.skipNewlines()
		arm, err := p.parseGroupSeq(stopKind)
		if err != nil {
			return nil, err
		}
		if arm == nil {
			return nil, fmt.Errorf("line %d: empty group alternative", p.peek().line)
		}
		arms = append(arms, arm)
		p.skipNewlines()
		if p.peek().kind == tokPipe || p.peek().kind == tokSlash {
			p.next()
			continue
		}
		break
	}
	if len(arms) == 1 {
		return arms[0], nil
	}
	return &Expr{Kind: ExprChoice, Items: arms, Line: startLine}, nil
}

func (p *pegParser) parseGroupSeq(stopKind tokKind) (*Expr, error) {
	var items []*Expr
	startLine := p.peek().line
	for {
		p.skipNewlines()
		cur := p.peek()
		if cur.kind == tokEOF || cur.kind == stopKind || cur.kind == tokPipe || cur.kind == tokSlash {
			break
		}
		if cur.kind == tokAction {
			p.next()
			continue
		}
		item, err := p.parseItem(true)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) == 1 {
		return items[0], nil
	}
	return &Expr{Kind: ExprSequence, Items: items, Line: startLine}, nil
}

// tryConsumeCapture checks for:
//   - bare capture: ident '='
//   - type-annotated capture: ident '[' balanced... ']' '='
//
// Crucially, `ident [opt]` WITHOUT a trailing `=` after the balanced `]` is NOT
// a capture — it leaves p.pos untouched so `ident` and `[opt]` parse as two
// sequence items.
func (p *pegParser) tryConsumeCapture() bool {
	if p.peek().kind != tokIdent {
		return false
	}
	// Bare capture: ident '='
	if p.peekAt(1).kind == tokEq {
		p.pos += 2
		p.g.StrippedBareCaptures++
		return true
	}
	// Type-annotated capture: ident '[' balanced ']' '='
	if p.peekAt(1).kind == tokLBrack {
		j := p.pos + 2
		depth := 1
		for j < len(p.toks) && depth > 0 {
			k := p.toks[j].kind
			if k == tokLBrack {
				depth++
			} else if k == tokRBrack {
				depth--
			} else if k == tokEOF || k == tokNewline {
				return false
			}
			j++
		}
		if depth == 0 && j < len(p.toks) && p.toks[j].kind == tokEq {
			p.pos = j + 1
			p.g.StrippedAnnotatedCaptures++
			return true
		}
	}
	return false
}

func (p *pegParser) parseItem(inGroup bool) (*Expr, error) {
	// Strip optional capture target (x=item or a[Type*]=item).
	p.tryConsumeCapture()

	cur := p.peek()
	switch cur.kind {
	case tokTilde:
		p.next()
		return &Expr{Kind: ExprCut, Line: cur.line}, nil
	case tokAmpAmp:
		p.next()
		// PEP 617 forced-error `&&atom` (e.g. `&&')'` or `&&NEWLINE`).
		nxt := p.peek()
		if nxt.kind == tokEOF || nxt.kind == tokNewline || nxt.kind == tokPipe || nxt.kind == tokSlash || nxt.kind == tokAction || nxt.kind == tokRParen || nxt.kind == tokRBrack {
			return &Expr{Kind: ExprForcedError, Line: cur.line}, nil
		}
		inner, err := p.parseAtomWithPostfix(inGroup)
		if err != nil {
			return nil, err
		}
		return &Expr{Kind: ExprForcedError, Inner: inner, Line: cur.line}, nil
	case tokAmp:
		p.next()
		inner, err := p.parseAtomWithPostfix(inGroup)
		if err != nil {
			return nil, err
		}
		return &Expr{Kind: ExprLookaheadPos, Inner: inner, Line: cur.line}, nil
	case tokBang:
		p.next()
		inner, err := p.parseAtomWithPostfix(inGroup)
		if err != nil {
			return nil, err
		}
		return &Expr{Kind: ExprLookaheadNeg, Inner: inner, Line: cur.line}, nil
	default:
		return p.parseAtomWithPostfix(inGroup)
	}
}

func (p *pegParser) parseAtomWithPostfix(inGroup bool) (*Expr, error) {
	atom, err := p.parsePrimary(inGroup)
	if err != nil {
		return nil, err
	}

	// Gather syntax: sep.elem+
	if p.peek().kind == tokDot {
		dotTok := p.next()
		elem, err := p.parsePrimary(inGroup)
		if err != nil {
			return nil, fmt.Errorf("line %d: invalid gather element after '.': %w", dotTok.line, err)
		}
		if p.peek().kind != tokPlus {
			return nil, fmt.Errorf("line %d: expected '+' after gather expression sep.elem, got %q", dotTok.line, p.peek().text)
		}
		p.next()
		atom = &Expr{Kind: ExprGather, Sep: atom, Elem: elem, Line: dotTok.line}
	}

	// Postfix quantifiers: ?, *, +
	for {
		switch p.peek().kind {
		case tokQMark:
			t := p.next()
			atom = &Expr{Kind: ExprOptional, Inner: atom, Line: t.line}
		case tokStar:
			t := p.next()
			atom = &Expr{Kind: ExprZeroOrMore, Inner: atom, Line: t.line}
		case tokPlus:
			t := p.next()
			atom = &Expr{Kind: ExprOneOrMore, Inner: atom, Line: t.line}
		default:
			return atom, nil
		}
	}
}

func (p *pegParser) parsePrimary(inGroup bool) (*Expr, error) {
	cur := p.peek()
	switch cur.kind {
	case tokIdent:
		p.next()
		return &Expr{Kind: ExprIdent, Name: cur.text, Line: cur.line}, nil
	case tokSingleLit:
		p.next()
		return &Expr{Kind: ExprLiteral, Value: cur.text, Category: LiteralSingle, Line: cur.line}, nil
	case tokDoubleLit:
		p.next()
		return &Expr{Kind: ExprLiteral, Value: cur.text, Category: LiteralDouble, Line: cur.line}, nil
	case tokLParen:
		p.next()
		inner, err := p.parseGroupExpr(tokRParen)
		if err != nil {
			return nil, err
		}
		p.skipNewlines()
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("line %d: unterminated '('", cur.line)
		}
		p.next()
		return &Expr{Kind: ExprGroup, Inner: inner, Line: cur.line}, nil
	case tokLBrack:
		p.next()
		inner, err := p.parseGroupExpr(tokRBrack)
		if err != nil {
			return nil, err
		}
		p.skipNewlines()
		if p.peek().kind != tokRBrack {
			return nil, fmt.Errorf("line %d: unterminated '['", cur.line)
		}
		p.next()
		return &Expr{Kind: ExprOptional, Inner: inner, Line: cur.line}, nil
	default:
		return nil, fmt.Errorf("line %d: unexpected token %q in PEG expression", cur.line, cur.text)
	}
}
