package lemonimport

import (
	"strings"
)

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokNumber
	tokDirective // %left, %token_class, etc.
	tokArrow     // ::=
	tokDot       // .
	tokPipe      // |
	tokLParen    // (
	tokRParen    // )
	tokLBrack    // [
	tokRBrack    // ]
	tokCodeBlock // { ... }
	tokQuoted    // "..."
)

type lexToken struct {
	kind tokKind
	text string
	pos  Pos
}

type condFrame struct {
	parentActive bool
	seenElse     bool
	openPos      Pos
}

type lexer struct {
	file      string
	src       string
	pos       int
	line      int
	lineStart int
}

func newLexer(file, src string) *lexer {
	if file == "" {
		file = "<input>"
	}
	return &lexer{
		file: file,
		src:  src,
		line: 1,
	}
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

func (l *lexer) curPos() Pos {
	return Pos{
		File: l.file,
		Line: l.line,
		Col:  l.pos - l.lineStart + 1,
	}
}

func (l *lexer) advance() byte {
	c := l.src[l.pos]
	l.pos++
	if c == '\r' {
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
		}
		l.line++
		l.lineStart = l.pos
	} else if c == '\n' {
		l.line++
		l.lineStart = l.pos
	}
	return c
}

func (l *lexer) skipBlockComment() error {
	startPos := l.curPos()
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
	return newSourceError(startPos, "unterminated block comment")
}

func (l *lexer) skipLineRemainder() {
	for !l.eof() && l.peek() != '\n' && l.peek() != '\r' {
		l.advance()
	}
}

func (l *lexer) skipCQuoted(quote byte) error {
	startPos := l.curPos()
	l.advance()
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
	return newSourceError(startPos, "unterminated %c literal in C block", quote)
}

func (l *lexer) readCodeBlock() (string, Pos, error) {
	startPos := l.curPos()
	l.advance() // '{'
	innerStart := l.pos
	depth := 1
	for !l.eof() {
		c := l.peek()
		if c == '/' && l.peekAt(1) == '*' {
			if err := l.skipBlockComment(); err != nil {
				return "", startPos, err
			}
			continue
		}
		if c == '/' && l.peekAt(1) == '/' {
			l.skipLineRemainder()
			continue
		}
		if c == '"' || c == '\'' {
			if err := l.skipCQuoted(c); err != nil {
				return "", startPos, err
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
			innerEnd := l.pos
			l.advance()
			if depth == 0 {
				return l.src[innerStart:innerEnd], startPos, nil
			}
			continue
		}
		l.advance()
	}
	return "", startPos, newSourceError(startPos, "unterminated C action block")
}

func isLemonIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isLemonIdentPart(c byte) bool {
	return isLemonIdentStart(c) || (c >= '0' && c <= '9')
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
			l.skipLineRemainder()
			continue
		}
		break
	}
	return nil
}

// preprocessInput blanks conditional lines and excluded text before the
// grammar lexer sees any comment or C action delimiters. Keeping line endings
// and byte lengths preserves the input's source coordinates.
func preprocessInput(file, src string, defines map[string]bool) (string, error) {
	lines := newLexer(file, src)
	var masked []byte
	var stack []condFrame
	active := true

	for !lines.eof() {
		start, pos := lines.pos, lines.curPos()
		lines.skipLineRemainder()
		end := lines.pos
		if !lines.eof() {
			lines.advance()
		}
		line := src[start:end]
		dir := leftMarginDirective(line)
		switch dir {
		case "%ifdef", "%ifndef":
			macro, err := conditionalMacro(line, dir, pos)
			if err != nil {
				return "", err
			}
			cond := defines[macro]
			if dir == "%ifndef" {
				cond = !cond
			}
			stack = append(stack, condFrame{
				parentActive: active,
				openPos:      pos,
			})
			active = active && cond

		case "%else":
			if len(stack) == 0 {
				return "", newSourceError(pos, "%%else without matching %%ifdef or %%ifndef")
			}
			top := &stack[len(stack)-1]
			if top.seenElse {
				return "", newSourceError(pos, "duplicate %%else in conditional block opened at %s", top.openPos.format(file))
			}
			top.seenElse = true
			active = top.parentActive && !active

		case "%endif":
			if len(stack) == 0 {
				return "", newSourceError(pos, "%%endif without matching %%ifdef or %%ifndef")
			}
			active = stack[len(stack)-1].parentActive
			stack = stack[:len(stack)-1]

		case "%if":
			return "", newSourceError(pos, "unsupported Lemon conditional directive %%if")

		default:
			if active {
				continue
			}
		}

		if masked == nil {
			masked = []byte(src)
		}
		for i := start; i < end; i++ {
			masked[i] = ' '
		}
	}
	if len(stack) > 0 {
		return "", newSourceError(stack[len(stack)-1].openPos, "unclosed conditional directive")
	}
	if masked == nil {
		return src, nil
	}
	return string(masked), nil
}

func leftMarginDirective(line string) string {
	if len(line) == 0 || line[0] != '%' {
		return ""
	}
	end := 1
	for end < len(line) && isLemonIdentPart(line[end]) {
		end++
	}
	if end < len(line) {
		switch line[end] {
		case ' ', '\t', '\f', '\v':
		default:
			return ""
		}
	}
	return line[:end]
}

func conditionalMacro(line, dir string, pos Pos) (string, error) {
	lx := lexer{file: pos.File, src: line, pos: len(dir), line: pos.Line}
	if err := lx.skipWSAndComments(); err != nil {
		return "", err
	}
	if lx.eof() || !isLemonIdentStart(lx.peek()) {
		return "", newSourceError(pos, "%s missing macro identifier", dir)
	}
	start := lx.pos
	for !lx.eof() && isLemonIdentPart(lx.peek()) {
		lx.advance()
	}
	macro := line[start:lx.pos]
	if err := lx.skipWSAndComments(); err != nil {
		return "", err
	}
	if !lx.eof() {
		return "", newSourceError(lx.curPos(), "unexpected token after %s %s", dir, macro)
	}
	return macro, nil
}

func lexAndPreprocess(file, src string, defines map[string]bool) ([]lexToken, error) {
	text, err := preprocessInput(file, src, defines)
	if err != nil {
		return nil, err
	}
	lx := newLexer(file, text)
	var out []lexToken
	for {
		if err := lx.skipWSAndComments(); err != nil {
			return nil, err
		}
		if lx.eof() {
			return append(out, lexToken{kind: tokEOF, pos: lx.curPos()}), nil
		}

		c, pos := lx.peek(), lx.curPos()
		start := lx.pos
		var kind tokKind
		switch {
		case c == '%':
			lx.advance()
			for !lx.eof() && isLemonIdentPart(lx.peek()) {
				lx.advance()
			}
			if lx.pos == start+1 {
				return nil, newSourceError(pos, "empty directive '%%'")
			}
			kind = tokDirective
		case c == '{':
			inner, blockPos, err := lx.readCodeBlock()
			if err != nil {
				return nil, err
			}
			out = append(out, lexToken{kind: tokCodeBlock, text: inner, pos: blockPos})
			continue
		case c == '"':
			lx.advance()
			for !lx.eof() && lx.peek() != '"' && lx.peek() != '\n' {
				lx.advance()
			}
			if lx.eof() || lx.peek() != '"' {
				return nil, newSourceError(pos, "unterminated quoted Lemon declaration argument")
			}
			lx.advance()
			kind = tokQuoted
		case c == ':' && lx.peekAt(1) == ':' && lx.peekAt(2) == '=':
			lx.pos += 3
			kind = tokArrow
		case c == '.':
			lx.advance()
			kind = tokDot
		case c == '|':
			lx.advance()
			kind = tokPipe
		case c == '(':
			lx.advance()
			kind = tokLParen
		case c == ')':
			lx.advance()
			kind = tokRParen
		case c == '[':
			lx.advance()
			kind = tokLBrack
		case c == ']':
			lx.advance()
			kind = tokRBrack
		case isLemonIdentStart(c):
			for !lx.eof() && isLemonIdentPart(lx.peek()) {
				lx.advance()
			}
			kind = tokIdent
		case c >= '0' && c <= '9':
			for !lx.eof() && lx.peek() >= '0' && lx.peek() <= '9' {
				lx.advance()
			}
			kind = tokNumber
		default:
			return nil, newSourceError(pos, "unexpected character %q in Lemon grammar", string(c))
		}
		out = append(out, lexToken{kind: kind, text: lx.src[start:lx.pos], pos: pos})
	}
}

func isValidLemonIdent(s string) bool {
	if s == "" || !isLemonIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isLemonIdentPart(s[i]) {
			return false
		}
	}
	return true
}

func trimSingleIdentFromBlock(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if !isValidLemonIdent(s) {
		return "", false
	}
	return s, true
}
