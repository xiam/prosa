// Package lemonimport parses a bounded, strictly language-neutral subset of
// Lemon (.y) grammar definitions and lowers them into deterministic Prosa
// fragments, host token bindings, and structured JSON conversion reports.
package lemonimport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Pos records a 1-based source location for diagnostics.
type Pos struct {
	File string `json:"file,omitempty"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}

func (p Pos) format(defaultFile string) string {
	f := p.File
	if f == "" {
		f = defaultFile
	}
	if f == "" {
		f = "<input>"
	}
	line := p.Line
	if line <= 0 {
		line = 1
	}
	col := p.Col
	if col <= 0 {
		col = 1
	}
	return fmt.Sprintf("%s:%d:%d", f, line, col)
}

// SourceError is a source-located conversion or parse error (file:line:col: msg).
type SourceError struct {
	Pos Pos
	Msg string
}

func (e *SourceError) Error() string {
	return fmt.Sprintf("%s: %s", e.Pos.format(""), e.Msg)
}

func newSourceError(pos Pos, format string, args ...any) error {
	return &SourceError{
		Pos: pos,
		Msg: fmt.Sprintf(format, args...),
	}
}

// PrecAssoc records the associativity of a Lemon precedence declaration.
type PrecAssoc string

const (
	PrecLeft     PrecAssoc = "left"
	PrecRight    PrecAssoc = "right"
	PrecNonAssoc PrecAssoc = "nonassoc"
)

// TokenDecl records a %token declaration or implicit terminal usage.
type TokenDecl struct {
	Name string `json:"name"`
	Pos  Pos    `json:"pos"`
}

// PrecTier records one %left, %right, or %nonassoc line in ascending order
// (higher Level binds tighter).
type PrecTier struct {
	Level   int       `json:"level"`
	Assoc   PrecAssoc `json:"assoc"`
	Symbols []string  `json:"symbols"`
	Pos     Pos       `json:"pos"`
}

// TokenClassDecl records a Lemon %token_class CLASS TOK1 TOK2 ... . declaration.
type TokenClassDecl struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Pos     Pos      `json:"pos"`
}

// FallbackDecl records a Lemon %fallback TARGET SRC1 SRC2 ... . declaration.
type FallbackDecl struct {
	Target  string   `json:"target"`
	Sources []string `json:"sources"`
	Pos     Pos      `json:"pos"`
}

// DirectiveRef records a recognized Lemon metadata directive ignored for syntax.
type DirectiveRef struct {
	Name   string `json:"name"`
	Symbol string `json:"symbol,omitempty"`
	Line   int    `json:"line"`
	Col    int    `json:"col"`
}

// RHSSymbol is one RHS element of a Lemon production alternative.
// If len(Members) > 0, it is an inline multiterminal (A|B) with Members in
// written order; otherwise Name names a single terminal, token class, or nonterminal.
type RHSSymbol struct {
	Name    string   `json:"name,omitempty"`
	Members []string `json:"members,omitempty"`
	Alias   string   `json:"alias,omitempty"`
	Pos     Pos      `json:"pos"`

	// Post-lowering automaton annotations (not serialized).
	GuardNot []string `json:"-"` // negative lookahead tokens emitted before this symbol
	Accepted []string `json:"-"` // effective terminal union when rewritten by %fallback/S-R
}

// Alternative is one Lemon production rule `lhs ::= rhs... . [prec] { action }`.
type Alternative struct {
	Symbols   []RHSSymbol `json:"symbols"`
	Prec      string      `json:"prec,omitempty"`
	PrecPos   Pos         `json:"precPos,omitempty"`
	HasAction bool        `json:"hasAction,omitempty"`
	Line      int         `json:"line"`
	Col       int         `json:"col"`

	// EndGuardNot holds negative lookahead tokens emitted at the end of this
	// alternative (from LR blocked reductions).
	EndGuardNot []string `json:"-"`
}

// Production groups all Lemon alternatives sharing the same LHS nonterminal
// in first-seen written order.
type Production struct {
	Name         string        `json:"name"`
	Line         int           `json:"line"`
	Col          int           `json:"col"`
	Alternatives []Alternative `json:"alternatives"`
}

// Grammar is the parsed representation of a preprocessed Lemon (.y) input.
type Grammar struct {
	Filename        string
	Defines         []string
	Start           string
	StartPos        Pos
	Tokens          []TokenDecl
	SymOrder        map[string]int // first-seen source order matching Lemon Symbol_new
	Precedence      []PrecTier
	TokenClasses    []TokenClassDecl
	ClassByName     map[string]*TokenClassDecl
	Fallbacks       []FallbackDecl
	FallbackMap     map[string]string // src -> target
	Directives      []DirectiveRef
	StrippedAliases int
	StrippedActions int
	Productions     []*Production
	ByName          map[string]*Production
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

// SHA256Hex returns the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
