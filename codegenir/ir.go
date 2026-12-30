// Package codegenir defines the language-neutral lowered intermediate
// representation shared by Prosa code generators (such as gogen and rustgen).
//
// codegenir consumes a resolved *fragments.Program plus language-neutral
// generation options and produces canonical symbol identities, lowered parser
// rules (node, root, expr precedence/tail, anyof, directly recursive lists,
// choice specs, and token predicates), original source spans, and
// source-located lowering refusals.
//
// Target-specific concerns (host binding types, host guards, emitted target
// expressions, and target source formatting) belong in backend packages, not
// in codegenir.
package codegenir

import (
	"github.com/xiam/leafkit/tree"
	f "github.com/xiam/prosa/fragments"
)

// Mode selects the target-neutral generation mode.
type Mode string

const (
	// ModeStandalone emits a self-contained lexer + parser runtime.
	ModeStandalone Mode = "standalone"
	// ModeHost emits host-bound parser rules without lexical declarations.
	ModeHost Mode = "host"
	// ModeLexicalOnly emits only lexical matcher declarations.
	ModeLexicalOnly Mode = "lexical-only"
)

// ChoicePolicy selects how multi-arm choices resolve alternatives.
type ChoicePolicy string

const (
	// ChoiceFirst commits to the first matching alternative in declaration order.
	ChoiceFirst ChoicePolicy = "first"
	// ChoiceLongest selects the alternative consuming the longest token span.
	ChoiceLongest ChoicePolicy = "longest"
	// ChoiceAll evaluates all alternatives and packs ambiguities (used by anyof).
	ChoiceAll ChoicePolicy = "all"
)

// Budgets carries language-neutral lookahead and execution budget defaults.
// Zero values leave the corresponding budget unset (runtime default).
type Budgets struct {
	DefaultLookahead   int
	UnboundedLookahead bool
	MaxInputBytes      int
	MaxTokenBytes      int
	MaxSteps           int
	MaxDepth           int
}

// RulePolicy overrides choice and lookahead behavior for a single declaration.
type RulePolicy struct {
	ChoicePolicy       ChoicePolicy
	Lookahead          int
	UnboundedLookahead bool
}

// Options configures lowering from *fragments.Program into a *Module.
type Options struct {
	// Mode selects standalone, host, or lexical-only lowering.
	// Empty defaults to ModeStandalone.
	Mode Mode
	// EntryRule optionally selects a declaration in Program.Files[0] as entry.
	EntryRule string
	// ChoicePolicy selects the default choice policy ("", "first", or "longest").
	ChoicePolicy ChoicePolicy
	// RulePolicies optionally overrides per-declaration choice/lookahead policy.
	RulePolicies map[f.Identity]RulePolicy
	// Budgets carries optional language-neutral lookahead/execution budgets.
	Budgets Budgets
}

// EntryRuleError marks a failure selecting an entry rule in the entry grammar.
type EntryRuleError struct{ Err error }

func (e *EntryRuleError) Error() string { return e.Err.Error() }
func (e *EntryRuleError) Unwrap() error { return e.Err }

// SymbolKind classifies a canonical declaration symbol.
type SymbolKind string

const (
	SymbolToken   SymbolKind = "token"
	SymbolSkip    SymbolKind = "skip"
	SymbolClass   SymbolKind = "class"
	SymbolPattern SymbolKind = "pattern"
	SymbolNode    SymbolKind = "node"
	SymbolRoot    SymbolKind = "root"
	SymbolAnyof   SymbolKind = "anyof"
	SymbolExpr    SymbolKind = "expr"
)

// IsParserRule reports whether k is a parser rule kind (node, root, anyof, expr).
func (k SymbolKind) IsParserRule() bool {
	return k == SymbolNode || k == SymbolRoot || k == SymbolAnyof || k == SymbolExpr
}

// Symbol is the canonical target-neutral identity for a declaration.
type Symbol struct {
	ID                 f.Identity
	FlatName           string
	Name               string
	Kind               SymbolKind
	File               string
	Line               int
	Span               tree.Span
	Recursive          bool
	ReachesAnyof       bool
	ReachableFromAnyof bool
}

// SymbolRef references a local or external declaration.
type SymbolRef struct {
	Identity f.Identity
	FlatName string
	Kind     SymbolKind
	External bool
}

// Module is the complete lowered codegen IR for a Prosa program.
type Module struct {
	// Program is the lowered *fragments.Program view (with directly recursive
	// lists rewritten on a private copy; the caller's Program is never mutated).
	Program *f.Program
	Mode    Mode
	// Entry is the selected entry symbol, or nil in rootless lexical-only mode.
	Entry        *Symbol
	ChoicePolicy ChoicePolicy
	Budgets      Budgets
	// Symbols lists all reachable declarations in deterministic Program order.
	Symbols []Symbol
	// Rules lists all lowered parser rules in deterministic Program order.
	Rules []Rule
	// Lexical lists all reachable lexical declarations in deterministic Program order.
	Lexical []LexicalRule
	// Literals lists unique inline parser literals in deterministic first-seen order.
	Literals []string
	// RecursiveLists records directly recursive lists lowered to base (sep item)*.
	RecursiveLists map[f.Identity]*RecursiveListInfo
	HasSkips       bool
	HasAnyof       bool
	HasRecursion   bool

	ruleIndex map[f.Identity]*Rule
	symIndex  map[f.Identity]*Symbol
}

// RuleByID returns the lowered parser rule for id, if present.
func (m *Module) RuleByID(id f.Identity) (*Rule, bool) {
	if m == nil {
		return nil, false
	}
	r, ok := m.ruleIndex[id]
	return r, ok
}

// SymbolByID returns the canonical symbol for id, if present.
func (m *Module) SymbolByID(id f.Identity) (*Symbol, bool) {
	if m == nil {
		return nil, false
	}
	s, ok := m.symIndex[id]
	return s, ok
}

// LexicalRule represents a reachable lexical declaration (token, skip, class, pattern).
// Lexical backends (such as ByteScan in gogen or #71 in Rust) consume the
// declaration's expression directly from Module.Program.
type LexicalRule struct {
	Symbol Symbol
	Decl   *f.Declaration
}

// Rule is a lowered parser rule (node, root, anyof, or expr).
type Rule struct {
	Symbol             Symbol
	ChoicePolicy       ChoicePolicy
	Lookahead          int
	UnboundedLookahead bool
	// Body is populated for node and root rules.
	Body *Expr
	// Anyof is populated for anyof rules.
	Anyof *AnyofRule
	// Expr is populated for expr (Pratt precedence) rules.
	Expr *ExprRule
	// RecursiveList is non-nil when this rule was lowered from a directly
	// recursive list declaration.
	RecursiveList *RecursiveListInfo
}

// AnyofRule holds the lowered top-level alternatives of an anyof declaration.
type AnyofRule struct {
	Alternatives []*Expr
	Span         tree.Span
}

// ExprOpForm classifies an expr operator.
type ExprOpForm string

const (
	OpPrefix  ExprOpForm = "prefix"
	OpInfix   ExprOpForm = "infix"
	OpPostfix ExprOpForm = "postfix"
)

// Assoc classifies infix operator associativity.
type Assoc string

const (
	AssocLeft     Assoc = "left"
	AssocRight    Assoc = "right"
	AssocNonAssoc Assoc = "nonassoc"
)

// ExprRule is a lowered Pratt precedence expression rule.
type ExprRule struct {
	Atom      *Expr
	Operators []ExprOperator
	Span      tree.Span
}

// ExprOperator is a lowered prefix, infix, or postfix operator in an expr rule.
type ExprOperator struct {
	Form   ExprOpForm
	Match  TokenPredicate
	Power  int
	Assoc  Assoc
	OpKind string
	// Tail is non-nil for postfix operators that carry a trailing expression.
	Tail *Expr
	Span tree.Span
}

// TokenPredicateKind distinguishes named token predicates from literal predicates.
type TokenPredicateKind string

const (
	PredicateTokenRef TokenPredicateKind = "token-ref"
	PredicateLiteral  TokenPredicateKind = "literal"
)

// TokenPredicate matches a single token by kind or literal spelling.
// Used in expr operator matchers and positive/negative lookahead predicates.
type TokenPredicate struct {
	Kind    TokenPredicateKind
	Ref     *SymbolRef
	Literal string
	Span    tree.Span
}

// ChoiceSpec records the resolved choice policy and lookahead for an ExprChoice.
type ChoiceSpec struct {
	Policy             ChoicePolicy
	Lookahead          int
	UnboundedLookahead bool
}

// ExprKind classifies a lowered parser expression node.
type ExprKind string

const (
	ExprRef          ExprKind = "ref"
	ExprLiteral      ExprKind = "literal"
	ExprChoice       ExprKind = "choice"
	ExprSequence     ExprKind = "sequence"
	ExprOptional     ExprKind = "optional"
	ExprZeroOrMore   ExprKind = "zero-or-more"
	ExprOneOrMore    ExprKind = "one-or-more"
	ExprExact        ExprKind = "exact"
	ExprCapture      ExprKind = "capture"
	ExprLookaheadPos ExprKind = "lookahead-pos"
	ExprLookaheadNeg ExprKind = "lookahead-neg"
)

// Expr is a lowered, target-neutral parser expression preserving original
// source spans.
type Expr struct {
	Kind        ExprKind
	Span        tree.Span
	Source      *f.Expr
	Ref         *SymbolRef
	Literal     string
	CaptureName string
	Count       int
	Choice      *ChoiceSpec
	Predicates  []TokenPredicate
	Children    []*Expr
}

// RecursiveListInfo records a directly recursive list declaration lowered to
// `base (sep item)*`.
type RecursiveListInfo struct {
	Base          *f.Expr
	Separator     *f.Expr
	LoweredBody   *f.Expr
	SeparatorText string
	Span          tree.Span
}
