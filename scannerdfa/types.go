// Package scannerdfa compiles Prosa lexical rules (named token and skip
// declarations plus reachable inline literals) into deterministic, flat
// byte-level DFA tables for target-neutral lexing.
package scannerdfa

import (
	"fmt"

	"github.com/xiam/leafkit/tree"
)

// MatcherKind classifies a compiled lexical matcher.
type MatcherKind string

const (
	MatcherToken   MatcherKind = "token"
	MatcherSkip    MatcherKind = "skip"
	MatcherLiteral MatcherKind = "literal"
)

// Matcher describes one compiled lexical rule in priority order.
// Lower index means higher priority on equal-length matches: named token and
// skip matchers come first in declaration order, followed by reachable inline
// literals.
type Matcher struct {
	Index    int
	Kind     MatcherKind
	Internal string
	Public   string
	Skip     bool
	File     string
	Span     tree.Span
}

// DeadState is the absorbing non-accepting state in every compiled DFA table.
const DeadState int32 = 0

// StartState is the initial state in every compiled DFA table.
const StartState int32 = 1

// Table is a flat, deterministic byte-level DFA scanner table.
//
// State 0 is always DeadState (non-accepting, all transitions lead to 0).
// State 1 is always StartState.
//
// For any state s in [0, NumStates) and input byte b:
//
//	class := t.ByteClasses[b]
//	next  := t.Transitions[int(s)*t.ClassCount + int(class)]
//
// Accept[s] is -1 when state s is non-accepting, or the winning Matcher.Index
// (highest priority / lowest index) when state s is accepting.
type Table struct {
	Matchers    []Matcher
	ByteClasses [256]uint8
	ClassCount  int
	NumStates   int
	Transitions []int32
	Accept      []int32
}

// TableBytes returns the approximate byte size of the flat DFA tables.
func (t *Table) TableBytes() int {
	return len(t.ByteClasses) + len(t.Transitions)*4 + len(t.Accept)*4
}

// Options bounds DFA construction. Zero fields use package defaults.
// Negative fields are invalid.
type Options struct {
	MaxNFAStates   int
	MaxDFAStates   int
	MaxTransitions int
	MaxTableBytes  int
}

// Default construction limits.
const (
	DefaultMaxNFAStates   = 65536
	DefaultMaxDFAStates   = 65536
	DefaultMaxTransitions = 4_000_000
	DefaultMaxTableBytes  = 16_000_000
)

func (o Options) withDefaults() (Options, error) {
	if o.MaxNFAStates < 0 || o.MaxDFAStates < 0 || o.MaxTransitions < 0 || o.MaxTableBytes < 0 {
		return Options{}, fmt.Errorf("scannerdfa: negative construction limit")
	}
	if o.MaxNFAStates == 0 {
		o.MaxNFAStates = DefaultMaxNFAStates
	}
	if o.MaxDFAStates == 0 {
		o.MaxDFAStates = DefaultMaxDFAStates
	}
	if o.MaxTransitions == 0 {
		o.MaxTransitions = DefaultMaxTransitions
	}
	if o.MaxTableBytes == 0 {
		o.MaxTableBytes = DefaultMaxTableBytes
	}
	return o, nil
}

// LimitKind identifies which DFA construction limit was exhausted.
type LimitKind string

const (
	LimitNFAStates   LimitKind = "nfa-states"
	LimitDFAStates   LimitKind = "dfa-states"
	LimitTransitions LimitKind = "dfa-transitions"
	LimitTableBytes  LimitKind = "dfa-table-bytes"
)

// LimitError reports a diagnosable, source-located construction-limit refusal.
type LimitError struct {
	Kind        LimitKind
	Limit       int
	Actual      int
	File        string
	Declaration string
	Span        tree.Span
}

func (e *LimitError) Error() string {
	loc := e.File
	if loc != "" && e.Span.Start >= 0 {
		loc = fmt.Sprintf("%s:%d", loc, e.Span.Start)
	}
	prefix := "scannerdfa"
	if loc != "" {
		prefix = loc
	}
	if e.Declaration != "" {
		return fmt.Sprintf("%s: %s: %s limit exceeded (%d > %d)", prefix, e.Declaration, e.Kind, e.Actual, e.Limit)
	}
	return fmt.Sprintf("%s: %s limit exceeded (%d > %d)", prefix, e.Kind, e.Actual, e.Limit)
}

// CompileErrorKind classifies a lexical compilation refusal.
type CompileErrorKind string

const (
	CompileCycle    CompileErrorKind = "cyclic-declaration"
	CompileNullable CompileErrorKind = "nullable-matcher"
)

// CompileError reports a diagnosable, source-located compilation refusal.
type CompileError struct {
	Kind        CompileErrorKind
	File        string
	Declaration string
	Span        tree.Span
	Message     string
}

func (e *CompileError) Error() string {
	loc := e.File
	if loc != "" && e.Span.Start >= 0 {
		loc = fmt.Sprintf("%s:%d", loc, e.Span.Start)
	}
	prefix := "scannerdfa"
	if loc != "" {
		prefix = loc
	}
	if e.Declaration != "" {
		return fmt.Sprintf("%s: %s: %s", prefix, e.Declaration, e.Message)
	}
	return fmt.Sprintf("%s: %s", prefix, e.Message)
}

// Token is a single non-skipped token produced by the reference DFA executor.
type Token struct {
	Kind         string
	MatcherIndex int
	Text         string
	Span         tree.Span
}

// ScanErrorKind classifies a runtime lexing error from the reference executor.
type ScanErrorKind string

const (
	ScanInvalidUTF8 ScanErrorKind = "invalid-utf8"
	ScanNoRules     ScanErrorKind = "no-rules"
	ScanNoMatch     ScanErrorKind = "no-match"
)

// ScanError reports a source-located lexing failure.
type ScanError struct {
	Kind    ScanErrorKind
	Source  string
	Span    tree.Span
	Message string
}

func (e *ScanError) Error() string {
	return e.Message
}
