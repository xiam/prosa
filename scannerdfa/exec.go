package scannerdfa

import (
	"fmt"
	"unicode/utf8"

	"github.com/xiam/leafkit/tree"
)

// Tokenize lexes input using the compiled flat DFA table.
// It rejects malformed UTF-8 before matching, resolves equal-length matches by
// matcher declaration order (named matchers before inline literals), omits
// skip matchers, and preserves exact UTF-8 byte spans.
func (t *Table) Tokenize(source, input string) ([]Token, *tree.Span, error) {
	return t.TokenizeBytes(source, []byte(input))
}

// TokenizeBytes lexes raw UTF-8 bytes using the compiled flat DFA table.
func (t *Table) TokenizeBytes(source string, input []byte) ([]Token, *tree.Span, error) {
	id := tree.SourceID(source)
	if !utf8.Valid(input) {
		offset := firstInvalidUTF8Offset(input)
		span := &tree.Span{Source: id, Start: offset, End: offset + 1}
		return nil, span, &ScanError{
			Kind:    ScanInvalidUTF8,
			Source:  source,
			Span:    *span,
			Message: fmt.Sprintf("%s: invalid UTF-8", source),
		}
	}
	if len(t.Matchers) == 0 {
		return nil, nil, &ScanError{
			Kind:    ScanNoRules,
			Source:  source,
			Message: "bytescan: no rules defined",
		}
	}

	var tokens []Token
	pos := 0
	stride := t.ClassCount
	for pos < len(input) {
		state := StartState
		bestMatch := int32(-1)
		bestEnd := pos
		cur := pos
		for cur < len(input) {
			cls := int(t.ByteClasses[input[cur]])
			next := t.Transitions[int(state)*stride+cls]
			if next == DeadState {
				break
			}
			state = next
			cur++
			if acc := t.Accept[state]; acc >= 0 {
				bestMatch = acc
				bestEnd = cur
			}
		}

		if bestMatch < 0 || bestEnd == pos {
			_, width := utf8.DecodeRune(input[pos:])
			if width <= 0 {
				width = 1
			}
			span := &tree.Span{Source: id, Start: pos, End: pos + width}
			text := string(input[pos : pos+width])
			return nil, span, &ScanError{
				Kind:    ScanNoMatch,
				Source:  source,
				Span:    *span,
				Message: fmt.Sprintf("%s:%d: no token for %q", source, pos, text),
			}
		}

		m := t.Matchers[bestMatch]
		if !m.Skip {
			tokens = append(tokens, Token{
				Kind:         m.Public,
				MatcherIndex: int(bestMatch),
				Text:         string(input[pos:bestEnd]),
				Span:         tree.Span{Source: id, Start: pos, End: bestEnd},
			})
		}
		pos = bestEnd
	}
	return tokens, nil, nil
}

func firstInvalidUTF8Offset(b []byte) int {
	for i := 0; i < len(b); {
		r, width := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && width == 1 {
			return i
		}
		i += width
	}
	return 0
}
