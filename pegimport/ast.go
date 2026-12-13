// Package pegimport parses PEP 617-style PEG (.gram) grammars and mechanically
// lowers them into rootless Prosa fragments, host-token bindings JSON, and
// conversion reports. The package is strictly language- and grammar-neutral.
package pegimport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// LiteralCategory distinguishes single-quoted ('...') from double-quoted ("...")
// literals in PEP 617-style PEG grammars.
type LiteralCategory string

const (
	LiteralSingle LiteralCategory = "single"
	LiteralDouble LiteralCategory = "double"
)

// Directive records a skipped top-level @directive header as neutral metadata.
type Directive struct {
	Name string `json:"name"`
	Raw  string `json:"raw,omitempty"`
	Line int    `json:"line"`
}

// Grammar is the parsed AST of a PEG .gram file.
type Grammar struct {
	Directives                []Directive
	Rules                     []*Rule
	ByName                    map[string]*Rule
	StrippedActions           int
	StrippedBareCaptures      int
	StrippedAnnotatedCaptures int
}

// Rule is one named PEG production with 1-based line anchor and alternatives.
type Rule struct {
	Name           string
	TypeAnnotation string
	Memo           bool
	Line           int
	Alternatives   []*Alternative
}

// Alternative is one top-level ordered-choice branch of a PEG rule.
type Alternative struct {
	Expr      *Expr
	HasAction bool
	Line      int
}

// ExprKind classifies a PEG expression AST node.
type ExprKind string

const (
	ExprIdent        ExprKind = "ident"
	ExprLiteral      ExprKind = "literal"
	ExprSequence     ExprKind = "sequence"
	ExprChoice       ExprKind = "choice"
	ExprGroup        ExprKind = "group"
	ExprOptional     ExprKind = "optional"
	ExprZeroOrMore   ExprKind = "zero_or_more"
	ExprOneOrMore    ExprKind = "one_or_more"
	ExprGather       ExprKind = "gather"
	ExprLookaheadPos ExprKind = "lookahead_pos"
	ExprLookaheadNeg ExprKind = "lookahead_neg"
	ExprCut          ExprKind = "cut"
	ExprForcedError  ExprKind = "forced_error"
)

// Expr is a 1-based line-anchored PEG expression node.
type Expr struct {
	Kind     ExprKind
	Name     string          // ExprIdent
	Value    string          // ExprLiteral
	Category LiteralCategory // ExprLiteral: LiteralSingle or LiteralDouble
	Items    []*Expr         // ExprSequence, ExprChoice
	Inner    *Expr           // ExprGroup, ExprOptional, ExprZeroOrMore, ExprOneOrMore, ExprLookahead*, ExprForcedError
	Sep      *Expr           // ExprGather
	Elem     *Expr           // ExprGather
	Line     int
}

// Clone deep-copies an Expr tree.
func (e *Expr) Clone() *Expr {
	if e == nil {
		return nil
	}
	cp := *e
	if len(e.Items) > 0 {
		cp.Items = make([]*Expr, len(e.Items))
		for i, it := range e.Items {
			cp.Items[i] = it.Clone()
		}
	}
	cp.Inner = e.Inner.Clone()
	cp.Sep = e.Sep.Clone()
	cp.Elem = e.Elem.Clone()
	return &cp
}

// SHA256Hex returns the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// VerifySHA256 compares data's SHA-256 digest against wantHex (case-insensitive).
func VerifySHA256(data []byte, wantHex string) error {
	want := strings.ToLower(strings.TrimSpace(wantHex))
	if len(want) != 64 {
		return fmt.Errorf("invalid expected sha256 %q: must be 64 hex characters", wantHex)
	}
	got := SHA256Hex(data)
	if got != want {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, want)
	}
	return nil
}
