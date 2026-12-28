# Go generation contract

`gogen.Generate`, `prosa generate-go`, and `prosa check` implement this
contract. Tests in `gogen/generate_test.go` compile and run generated packages
without importing Prosa. `cmd/prosa/main_test.go` covers the CLI and
defining-file diagnostics. The [guide](../generate-go.md) shows installation
and invocation.

## Inputs, ownership and selection

The frontend owns parsing, canonical import resolution, namespace checking,
reference kinds and source locations, as specified in [frontend.md](frontend.md).
The generator consumes `Program`, `Declaration.Expression`, canonical identities
and original spans. It never parses flattened `Source()` or `Body`. It lowers
these expressions to a template model and executes Go `text/template`, then
`go/format`. Templates and the runtime text are generator sources; generated Go
is an artifact.

The `generate-go` CLI accepts `-in`, `-out`, `-package`, optional
`-choice-policy first|longest`, and optional `-lexical-only`. Without a selection
it requires a language and root (unless `-lexical-only` is set on a metadata-free
rootless lexical fragment). `-select Name` selects a public declaration in
a metadata-free rootless fragment. `-entry-rule Name` instead selects an entry
declaration in an existing language/root file. The two selection flags are
mutually exclusive. Names supplied by either flag are unqualified names in that
file. `prosa check` accepts the same `-in`, `-select`, `-entry-rule`,
`-bindings`, `-choice-policy`, and `-lexical-only` flags without `-out` or `-package`, runs frontend compilation and
Go generation validation without writing files, and preserves defining-file
diagnostics while attributing binding and entry-rule errors to their respective
input files (`TestCheckCommand`, `TestCheckAndGenerateChoicePolicySkipAndStandaloneRecursion`).

When `-lexical-only` (`Options.LexicalOnly`) is set, generation is restricted to
metadata-free rootless fragments whose emission closure contains only `class`,
`pattern`, and `token` declarations (`-lexical-only` is mutually exclusive with
`-bindings`, `-entry-rule`, and `-choice-policy`). Ordinary validation still runs
across `ValidationDeclarations`, while non-lexical declarations outside the
selected emission closure are not rejected by the lexical-only kind restriction.
With `-select Name` it emits `Name` and its transitive lexical dependencies;
without `-select` it emits all entry lexical declarations and their dependencies
in deterministic declaration order. Output contains only pure ByteScan `core.Class` and `scan.Rule` constructors
(plus `prosaEmptyLex` only when an empty matcher such as `{0}`, `""`, `i""`, or
`ascii:""` is lowered, `prosaFold` only when a Unicode-folded class expression
— whether `i[...]` or a folded class literal such as `class Folded = i"a"` —
emits a call to `prosaFold`, `prosaASCIIFold` only when an ASCII-folded class
expression — whether `ascii:[...]` or `class Folded = ascii:"a"` — emits a call
to `prosaASCIIFold`, and the `"unicode"` import only when the emission closure
lowers a Unicode class atom `\p{Name}` to `core.UnicodeTables(unicode.<Name>)`
or emits `prosaFold`; Unicode-folded pattern/token literals `i"a"` lower to
`core.LiteralIgnoreCase`, while ASCII-folded pattern/token literals
`ascii:"..."` lower directly to pure ByteScan `core.Rune(core.RuneSet(...))` /
`core.Literal(...)` / `core.Sequence(...)` matchers with neither `"unicode"`
nor `core.LiteralIgnoreCase`), with zero `leafkit/parser` or
`leafkit/tree` imports and no `Node`, `Builders`, `Tokens`, `Lexer`, `Grammar`,
or `Parse` symbols. Standalone mode likewise emits `prosaFold` only when a
Unicode-folded class is lowered, emits `prosaASCIIFold` only when an
ASCII-folded class is lowered, and imports `"unicode"` only when the emission
closure lowers a Unicode class (`\p{Name}`) or `prosaFold`.

Every entry declaration, including unused ones, and all declarations it depends
on are validated before rendering. Unused imported declarations outside this
closure still receive frontend syntax, namespace and reference-kind checks.
Emission follows only the selected declaration's dependencies. In a standalone
root grammar without explicit selection, all entry tokens and skips also participate, as
specified in [grammar.md](grammar.md#files-and-namespaces). A selected rootless
node fragment or explicitly selected node/root entry rule emits only its
dependencies plus active entry `skip` declarations; lexical-only selections emit
only their dependencies. The public frontend still activates all entry fragment tokens and skips for `Tokens` and
`Source()`; the generator computes its own emission closure. Validation is
deliberately wider than emission.

Output is one caller-selected Go package file. The caller creates its parent
directory. The CLI replaces that file only after successful validation and
formatting; validation failure preserves the previous output. Output contains
no absolute grammar paths, timestamps or machine identity. The same source
graph, bindings, options and Prosa revision produce identical bytes, including
when source files move together to another directory. Import aliases are sorted;
rule and token ordering follows the frontend's written traversal order.

## Standalone parsers and matchers

With no `-bindings`, classes produce `ProsaName() core.Class`; patterns,
tokens and skips produce `ProsaName() scan.Rule`. Node, expr and root declarations produce
`ProsaName() p.Rule` (`expr` lowers to LeafKit `p.Expr`). Flattened names disambiguate imported declarations.
ByteScan core combinators preserve lexical match ends through sequence and
repetition. `Lexer(io.RuneReader)` registers active named tokens and skips first
in written declaration order, then
one matcher per distinct active node literal in encounter order. ByteScan's
longest match wins; ties prefer a named matcher (`token` or `skip`), then the first named declaration.
Scanner-internal token IDs have a separate namespace and map back to public
Prosa kinds in `Tokens`; a valid token named `UNKNOWN` therefore cannot collide
with ByteScan's unmatched-token sentinel. `Lexer` exposes these internal scanner
IDs; use `Tokens` for the public kinds. A node literal uses LeafKit `p.Word`,
so it tests the complete token text while
retaining the lexer's selected kind.

`Tokens(source, input)` returns every non-skipped token with exact UTF-8 byte spans,
omitting matches from active `skip` declarations while preserving byte offsets on
remaining tokens, and rejects unknown characters and invalid UTF-8. Grammars
without `skip` declarations omit the skip table and skip filtering.
If the selection is a node/root, `Grammar()` returns its LeafKit grammar (with
every emitted node/root rule registered for `p.Ref` resolution) and
`Parse(source, input)` consumes the complete input and returns its AST root.
Standalone rootless lexical selections export reusable matchers and `Lexer`;
they do not expose `Parse` or `Grammar`.

The generic AST is `Node`, with `Info`, `Child`, directly owned `Tokens`, node
`Children` and `Fields map[string][]Value`. A `Value` contains either a token or
a node. Captures preserve leaf kinds and source order. Required, optional and
list fields all use slices; absence is an empty/missing slice. Child captures
contain the child node, not a second copy of its token leaves. Uncaptured node
children remain available through `Children`. Consumers can use `Grammar` and
replace `Builders()` with their own LeafKit builders for concrete AST types.

Generated standalone code depends on Go's standard library, ByteScan v0.7.0
and LeafKit v0.1.1 (the module's pinned versions). It does not depend on Prosa
or any downstream parser package at runtime. `TestAssignments`,
`TestLexicalPrecedenceAndEnds` and `TestFragmentEmissionAndLexicalCoverage`
exercise captures, tie priority, maximal munch, lexical backtracking ends,
folding, complements, zero-length lexical components and decimal exact counts.

## Structured diagnostics and scoped recovery

Standalone parser packages export `ParseWithDiagnostics(source, input string,
options ParseOptions) (ParseResult, error)`. `ParseOptions{}` reports malformed
input without enabling recovery. The returned result holds the AST in
`Root` on complete recognition and any input problems in `Diagnostics`.
A lexical or unrecovered syntax failure produces one diagnostic and a nil
root. Configuration, resource, source and construction failures return Go
errors. LeafKit errors preserve their category for `errors.Is`, including
`parser.ErrGrammar`, `parser.ErrLimit`, `parser.ErrSource` and
`parser.ErrBuild`. Scanner configuration and token-size errors retain their
ByteScan identity and also match `parser.ErrGrammar` and `parser.ErrLimit`
respectively. `ParseOptions.Limits` uses LeafKit's zero-value defaults unless
specified. `Parse(source, input)` continues to use the strict grammar and
return its AST or error as before.

Each `Diagnostic.Span` gives the original offending token's half-open UTF-8
byte span, the zero-width EOF point, or the first invalid UTF-8 byte span.
`DiagnosticLexical` covers unmatched scanner input and invalid UTF-8. A
`DiagnosticSyntax` or `DiagnosticMissingValue` carries the original LeafKit
`Found` offer and `Expected` patterns. Expected patterns can be compared
with `parser.Kind`, `parser.Word` or `parser.EndOfFile` without interpreting
a formatted error message.

Set `ParseOptions.Recovery` to a `RecoverySite` with the flattened production
name and one capture name. The production must be an emitted node or root.
The capture must occur once in the production's own expression and be a direct,
required member of its outer sequence after a prefix that always consumes at
least one token. Grouping around the sequence, capture and operand is
transparent. A name may select a direct named token or a single literal.
The selector rejects choices, repetitions, optional or duplicate sites,
nullable prefixes and captures of child nodes. Invalid selectors match
`parser.ErrGrammar`.

Set `SyncToken` to a declared token kind emitted by the lexer, or set
`AtEOF: true` alone. The selected capture's failure skips to that token or
EOF. The synchronization token stays available to the surrounding grammar.
With EOF-only synchronization, the scan skips until EOF. At the boundary,
an empty repair leaves the input position unchanged. The surrounding grammar
must consume a remaining separator or complete at EOF for the repaired tree
to be returned.

A retained repair produces one `DiagnosticMissingValue` with `Recovered`
set. `RepairSpan` runs from the start of the first skipped token through the
end of the last skipped token, excluding the separator. When no tokens are
skipped it is zero-width at the offending token's start or EOF. The failed
field and skipped tokens are absent from the AST. Completed fields and later
siblings are retained under their ordinary names. Repairs in rejected
alternatives contribute neither diagnostics nor captures. A later unrecovered
syntax failure returns only the terminal syntax diagnostic. Lexing finishes
before parsing, so a lexical failure produces no partial tree.

`TestGeneratedRecovery` exercises clean and repaired records, UTF-8 locations,
strict compatibility, synchronization, failed selectors, and speculative
choice rollback in generated packages.

## Input, scanner and parser limits

`TokensWithLimits(source, input, scanLimits)` applies `ScanLimits` when lexing
standalone input. `ParseWithDiagnosticsAndScanLimits(source, input, options,
scanLimits)` applies the same limits during a diagnostic parse, and continues
to use `ParseOptions.Limits` for LeafKit.

| Setting | Boundary |
| --- | --- |
| `ScanLimits.MaxInputBytes` | Inclusive byte length of the supplied string, including trivia. The check runs before UTF-8 validation and scanner construction. |
| `ScanLimits.MaxTokenBytes` | Inclusive byte bound for one open ByteScan token, including skipped tokens and speculative scanning. A token requiring more bytes fails before emission. |
| `ParseOptions.Limits.Steps` | LeafKit work budget for recognizing the fully tokenized input. |
| `ParseOptions.Limits.RetainedBytes` | LeafKit replay-distance budget in source bytes. For generalized recognition, the chart measures from the initial mark. |

Zero scan limits leave scanning unbounded as before. Zero LeafKit limits
select the pinned library's finite defaults. Negative limits return a
configuration error matching `parser.ErrGrammar`. Existing `Lexer`, `Tokens`,
`Parse`, `ParseWithDiagnostics` and `ParseOptions` retain their signatures or
shape and existing default settings.

Exhaustion through the diagnostic parse or bounded tokenization returns a Go
error with no tokens, root or input diagnostics from that call. Use `errors.As`
to extract `*LimitError` and check `Stage` for `LimitInput`, `LimitScanner` or
`LimitParser`. Every `*LimitError` matches `parser.ErrLimit` via `errors.Is`.
Scanner exhaustion also matches `bytescan.ErrTokenTooLarge`. `ParseWithDiagnostics`
uses the same error type for LeafKit exhaustion when no scan limits are supplied.

The bounded scanner uses ByteScan's token byte guard on a dedicated cursor
without a separate cursor retention limit. ByteScan can read the rune that
crosses the token bound even when its context window is full, then fail the
open token without emitting it. The bound covers speculative reads for that
token. The cursor can additionally retain committed context and buffer input
for decoding. The token bound sets neither a cursor-wide cap nor a memory cap.

The caller already owns the input string. The generated runtime still buffers
all significant tokens before starting LeafKit, and its token source retains
the buffered slice for the parse. LeafKit's retention limit measures replay
distance and does not cap that allocation or total memory usage. The input byte
limit is the aggregate guard before token materialization, while the token byte
limit guards one open scan. See the [Go guide](../generate-go.md#bound-generated-scanning-and-parsing)
for usage.

`TestGeneratedBudgets` verifies the three- and four-byte thresholds on `éé`,
the input guard before lexical diagnostics, UTF-8 and skipped trivia after a
full scanner context window, exhaustion during a tentative longer match,
small and sufficient LeafKit budgets on 32 one-byte tokens, invalid limits,
and the existing caller signatures and default results.

## Choice configuration

The [grammar choice contract](grammar.md#node-choice-and-commitment)
describes local commitment, rollback and complete parse success. The generator
selects the policy for each multi-arm parser choice from its enclosing
declaration.

1. With host bindings, take the declaration's explicit `rules` entry when
   present. An omitted declaration uses `defaultRules` if configured. These
   are whole-entry defaults. An explicit entry with no `choicePolicy` inherits
   the global option even when `defaultRules` names a policy.
2. Use the selected binding's nonempty `choicePolicy`, or fall back to
   `-choice-policy` / `Options.ChoicePolicy`. With neither, use `first`.
   Standalone generation uses only the global option and the built-in default.

A binding's `lookahead` supplies a nonnegative accepted-token budget for
`first` choices in that declaration. Zero or omission uses one token.
A positive budget on a binding that emits a multi-arm `longest` choice is
invalid. Setting both to nondefault values explicitly on `defaultRules` is
invalid even if that configuration is unused. Unbounded lookahead is itself
exclusive with a positive budget or effective `longest`. Under
`unboundedLookahead: true`, a failed trial can roll back across its accepted
token prefix up to the parser's overall work limits. Success still commits.
The setting also allows rollback of a failed `?` operand or a failed
additional `*` or `+` iteration. The initial `+` operand remains mandatory.
These settings govern parser choices and the specified repetition attempts.
The `&` and `!` predicates still test one significant token.

The standalone builder publishes captures from the retained reading in
`Node.Fields`. Failed or discarded trials contribute no values. Each field,
including a required field, uses a slice. A missing map key and an empty
slice both yield zero values. Host builders receive retained capture parts
and define their own representation. The backend validates declared field
shapes against the grammar's structural paths, including shadowed alternatives.
A capture of a choice yielding one child retains its concrete kind.

`TestChoicePolicyLongestAndCompatibility`, `TestConfigureFirstWithLookahead`,
`TestUnboundedLookaheadRuntimeRollback` and the
[runnable choice example](../../examples/choices/example_test.go)
check these settings, including byte-identical Go output for the default and
explicit `first`.

### Ambiguous declarations (`anyof`)

For each `anyof Name = alt1 | alt2 | ...` declaration, the standalone generator
emits `p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Name"}, p.Make("Name", tree.Kind("Name"), ...), ...)`.
When a grammar contains at least one emitted `anyof` declaration:

- `Builders()` includes an `Ambiguity` builder returning a `*Node` with kind
  `tree.KindAmbiguity` (`leafkit:ambiguity`), empty `Fields`, and the surviving
  readings in `Children`.
- `Parse` and `ParseWithDiagnostics` unwrap whole-input `leafkit:ambiguity`
  roots by stripping each child's synthetic `$file` wrapper and setting the
  ambiguity node's span to the span of the unwrapped root readings so
  `tree.Validate` succeeds even with trailing skipped input.
- `prosaRecoveryProductions` omits every `anyof` rule and every production
  reachable from an `anyof` rule, so `ParseWithDiagnostics` returns an error
  matching `parser.ErrGrammar` for those recovery sites.

Grammars without `anyof` emit byte-identical Go code to prior versions (no
`Ambiguity` builder or root-unwrapping helper). `TestAnyofExamples1To4`,
`TestAnyofRecoveryRefusal`, `TestAnyofLeftRecursionAndShadowing`,
`TestNoAnyofHasZeroAmbiguityBoilerplate`, and `TestCLI_AnyofCheckAndRefusals`
verify these contracts.

With [host bindings](#typed-host-bindings), an `anyof` declaration needs a rule
binding with `slot` and `kind`, from `rules` or from `defaultRules`. The
generator emits
`p.Choose(p.ChoiceSpec{Policy: p.All, Slot: <slot>}, p.Make(<slot>, <kind>, alt1), p.Make(<slot>, <kind>, alt2), ...)`,
where `<slot>` and `<kind>` are the binding's Go expressions, as for a `node`.
The slot expression is evaluated once for the choice and once per
alternative, so it must yield the same `string` each time.

- A `guard` wraps each alternative separately:
  `p.Guard(p.Make(<slot>, <kind>, altN), <guard>)`. The predicate accepts or
  rejects one reading at a time and sees the same view as a guard on a `node`.
- A transparent binding (no `slot` and `kind`, or `defaultRules` with
  `transparent: true`) fails with a `BindingError` at the declaration,
  because LeafKit's `All` policy packs readings into a slot.
- `parameters` and `arguments` work as on an acyclic `node`; recursive
  `anyof` cycle members refuse them as recursive `node` rules do.
- Capture validation (`fields`, `fieldOperands`, `requireDirectCaptures`,
  `exactToken`, `requiredTokens`) treats the top-level alternatives as the
  alternatives of a `node` choice. `anyof` rules take part in recursion
  checks and `<Prefix>RegisterRules` as `node` rules do.
- A choice nested inside an alternative uses the binding's effective
  `choicePolicy`, `lookahead` and `unboundedLookahead`. The top-level
  alternatives are a `p.All` choice, so `lookahead` with `longest` is accepted
  on an `anyof` binding without nested choices. A `longest` choice that can
  reach an `anyof` rule is refused, using each rule's effective policy.
- Output for bindings whose grammar has no emitted `anyof` declaration is
  unchanged.

In host mode Prosa emits only rule functions. The host must:

- supply `Builders.Ambiguity`, which returns a node of kind
  `tree.KindAmbiguity` with the readings as children in the given order
  (LeafKit v0.1.1 substitutes a default only when the builder node type is
  `tree.Node`);
- handle a `leafkit:ambiguity` root from `Run` when readings end at different
  positions, where each child is a whole-input reading from the `File`
  builder;
- exclude `anyof` rules and productions reachable from them from its own
  recovery sites.

`TestAnyofHostBindings` compiles and runs a host token source and host-map
guards over two `anyof` rules and a recursive rule, and checks that a guard
on an `anyof` binding removes one reading. `TestAnyofHostBindingRules` and
`TestCLI_AnyofCheckAndRefusals` cover binding forms and refusals.

## Typed host bindings

`-bindings FILE.json` emits only host `p.Rule` functions. The host supplies
lexing, builders, grammar composition and semantic predicates. Prosa has no
dependency on downstream host parser packages. The JSON schema is the exported `gogen.Bindings`
Go type; unknown JSON fields and trailing values are rejected.

| Binding | Contract |
| --- | --- |
| `imports` | Map of Go alias to import path. `p` is reserved for LeafKit parser; only aliases referenced by emitted functions are imported. |
| `prefix` | Generated function prefix; default `Prosa`. Combined declaration names must be valid Go identifiers. |
| `operands` | Map of external Prosa name to `{kind, rule, pattern?}`. Kind is `token` or `node`; `rule` is a Go expression yielding `p.Rule`. Optional `pattern` (token operands only) is a Go expression yielding `p.Pattern` and is required whenever that token is used as an `expr` operator matcher or inside a `&` / `!` lookahead predicate. |
| `literals` | Map of decoded literal text to host Go rule expression (`p.Rule`). An absent binding uses `p.Tok(p.Word(text))`. |
| `literalPatterns` | Optional map of decoded literal text to host Go pattern expression (`p.Pattern`) for `expr` operator matchers and `&` / `!` lookahead predicates. When absent for an `expr` or lookahead literal matcher, a matching `literals[text]` override fails at the defining expression; otherwise `p.Word(text)` is used. |
| `defaultRules` | Optional `{slotPrefix?, kindPrefix?, choicePolicy?, lookahead?, unboundedLookahead?, transparent?}` object enabling automatic host bindings for every `node`, `anyof`, `root`, and `expr` declaration omitted from `rules`. `transparent: true` is refused when an `anyof` declaration relies on it. Omitting `defaultRules` retains strict per-rule binding requirements. |
| `rules` | Map of declaration selector to `RuleBinding`. Required for every `node`/`anyof`/`expr`/`root` in the validation closure unless `defaultRules` is set; explicit entries always override `defaultRules` and enforce their full field/capture/invariant contract. |

A declaration selector is its unique unqualified name, or `relative/file.prosa#Name`
relative to the entry file's directory. Imported identities retain their own
binding, even when their flattened Go name changes. Ambiguous names require the
file-qualified form. External operands use their unqualified names. Capture
operand names are
matched against the capture's resolved references; token invariant names are
resolved from that declaration's transitive token references. An unrelated
same-named declaration in another module cannot override an external operand.
Use file-qualified selectors when multiple referenced internal tokens share a
name.

| Rule binding | Meaning |
| --- | --- |
| `slot`, `kind` | Go expressions passed to `p.Make`. Supply both or neither. Omission emits a transparent rule, useful for inherited alternatives. An `anyof` declaration requires both. |
| `guard` | Go expression yielding `func(p.View) bool`, wrapping the result in `p.Guard` (each alternative's `p.Make` for `anyof`). The guard sits outside `p.Make`, so its view holds the built node and the predicate reads the node's tokens with `v.Parts.Tokens("")`, not by capture name. |
| `parameters` | Ordered `{name, type}` function parameters, for example an inherited `p.Rule`. |
| `arguments` | Ordered Go expressions passed by other emitted functions when calling this rule. Count must equal parameter count. |
| `lookahead` | Nonnegative LeafKit choice lookahead budget; zero uses LeafKit's default one token. Applies to choices within this declaration. Mutually exclusive with `unboundedLookahead: true`. |
| `unboundedLookahead` | Optional boolean enabling unbounded PEG ordered-choice and quantifier rollback under `choicePolicy: "first"`. Mutually exclusive with `lookahead > 0` and effective `choicePolicy: "longest"` (rejected with `BindingError`). When active, multi-arm choices emit `p.Choose(p.ChoiceSpec{Policy:p.First, Lookahead:math.MaxInt}, ...)`, `?` emits `p.Opt(p.Choose(..., body))`, `*` emits `p.Many(p.Choose(..., body))`, and `+` emits `p.Seq(body, p.Many(p.Choose(..., body)))`. Imports standard `"math"` only when emitted (rejecting colliding host `"math"` import aliases, generated `math` constructor names, and `math` parameters on rules that emit `math.MaxInt`). Bindings omitting `unboundedLookahead` remain byte-identical. |
| `choicePolicy` | Optional per-rule LeafKit choice policy: `"first"` (`p.First`, default) or `"longest"` (`p.Longest`). Overrides `Options.ChoicePolicy` / `-choice-policy` for choices within this declaration. |
| `fields` | Map of capture name to `{operand, shape}`; shape is `required`, `optional` or `list`. Every capture must be declared, with matching resolved operand and inferred shape. |
| `fieldOperands` | Map of field name to a nonempty allowed operand identity array. Use instead of that field's single `operand`. The field still declares `shape` in `fields`. |
| `requireDirectCaptures` | Optional list of resolved operand selectors. Every reference to a designated operand written in this rule must be directly inside a declared matching capture field. |
| `exactToken` | Require the whole rule to consume exactly one token, of this bound token identity, on every syntactic successful path. |
| `requiredTokens` | Require each listed bound token identity to be consumed on every syntactic successful path. Other tokens may also be consumed. |

Every resolved external reference is checked against the actual generator
bindings, including token/node kind agreement. This also applies to API callers
that assembled frontend options independently of the generator bindings.
Go expressions are parsed for valid syntax, not executed during generation.
The consuming Go compiler checks host types and identifiers. Operand rule
expressions are trusted to honor their declared token/node behavior and to be
pure under LeafKit's callback contract. An external token counts as one token of
its Prosa identity, even if the host maps it to a differently named lexical kind.
External nodes have unknown token consumption (zero to unbounded), so they cannot
establish an exact-token or required-token proof.

A host capture field accepts either the existing `fields[name].operand` spelling
or a nonempty `fieldOperands[name]` array, never both. A set requires a declared
field with an empty operand and its usual shape. The exported `Field` Go type
retains its original two string fields, positional construction and equality;
Go callers set the new `RuleBinding.FieldOperands` map for multi-kind fields.
`TestLegacyFieldSourceCompatibility` compiles the legacy form from an external
test package. Resolve every array member against the
actual capture references; the resulting set must equal the grammar's possible
operand identities that can contribute values, with no duplicates. Exact-zero
subterms contribute no capture identities; full structural and reference checks
still visit them, including exact-zero wrappers around whole captures. The existing single-operand form preserves its historical structural identities
and cardinality, including mixed live/dead captures and list shape inferred from
repetition of a dead capture. Explicit `fieldOperands` bindings use live
identities and cardinality: repeating zero contributions cannot turn one live
capture into a list. Both forms preserve the actual parser and AST behavior;
only their validation contracts differ. An allowed set is not an ordered
dispatch table. Capturing `(FunctionCall | Scalar)->arguments` retains
the concrete matched child; it introduces no wrapper. Repeated captures append
in source order, including mixed child kinds. `TestChoiceCaptureAllowedKinds`
checks mismatches; existing scalar-only binding tests retain the single-operand
behavior.

Capture shape and token consumption are independent checks. A captured named
node counts as one direct child, while token-consumption checks expand its body
through imported dependencies. Transparent host rules also expand for direct
child cardinality checks. Repeated captures append; optional branches contribute
zero; alternatives combine minimum and maximum counts. A capture operand must
yield exactly one direct token or node. Nested capture wrappers are unsupported.
A transparent host rule cannot
declare captures: they would flow across its function boundary into another
builder, invalidating that builder's field inventory. Supply `slot` and `kind`
for any host rule with captures; the diagnostic points to that rule's definition.
`required` means exactly one value on every path, `optional` means at most one,
and `list` means some path can produce more than one.

Direct-capture requirements are opt-in and independent of field shape and token
consumption. For example, `requireDirectCaptures: ["shared/count.prosa#Count"]`
rejects `shared.Count->count shared.Count` at the second reference, even though
`count` still has exactly one captured value. Several declared fields can name
the same operand: both `Count->first | Count->count` branches are valid when
`first` and `count` are declared optional Count fields.

An unqualified requirement name resolves from references written in that rule's
typed expression. A file-qualified selector identifies one internal declaration;
external token and node operands use their unqualified names. Unrelated declarations
elsewhere cannot change the identity. If the rule references two internal operands
with the same unqualified name, use their file-qualified selectors. An unknown,
ambiguous or unreferenced requirement produces a defining-rule diagnostic.

The check visits every written alternative, group and quantifier, including a
zero-count occurrence. A capture can wrap a group or choice that yields exactly
one instance of any operand in its declared set. Repetition around a capture is also valid
with the declared list shape. The checker does not traverse a named operand's
body: that declaration has its own binding contract. Every designated occurrence
must feed a declared field whose allowed set contains that identity directly in the current rule; a capture of
a wrapper node cannot stand in for a capture of an operand in another rule.
Existing restrictions on transparent host captures and nested captures still
apply. `requireDirectCaptures` changes validation only. Omitting it preserves
previous behavior and generated code; adding it to a valid grammar also leaves
the generated bytes unchanged.

`TestDirectCapturesSQL` covers the shared-fragment host-binding fixtures under
`gogen/testdata/hostbindings/`, retained required fields plus bare Count
mutations, and compatibility. `TestDirectCapturesSQLRuntime` compiles and runs
both fixtures and an alternative using two Count field names.
`TestDirectCapturesAlternativesGroupsAndCounts`,
`TestDirectCapturesResolvedIdentity`,
`TestDirectCapturesExternalNodesAndValidationClosure` and
`TestDirectCapturesOtherInternalOperands` cover typed expression forms, unrelated
same-named declarations, external nodes, internal operands and unselected entry
rules with imported dependencies. `TestGenerateGoDirectCapturePreservesOutput`
asserts the offending-reference span and unchanged CLI output for both fixtures.

Consumption proofs conservatively include all written alternatives, irrespective
of choice priority or a host guard rejecting some inputs. They do not infer
semantics from Go expressions. `Count = Number?` violates `exactToken: Number`.
`WithTies = WithKeyword TiesKeyword | WithKeyword` violates
`requiredTokens: [TiesKeyword]`. Diagnostics point to the defining declaration
body's file and physical line, including an imported Count, rather than the
import or binding file. `TestSQLConsumptionDiagnostics` and
`TestGenerateGoSQLValidation` exercise both failures through API and CLI.
`TestValidationScopeAndUnsupported` checks unused entry rules and their imported
dependencies. `TestSQLHostAndFragmentBindings` compiles the dialect-root fixture,
a SELECT host composition and two different host bindings of shared Count.
`TestHostParametersAndLookahead` covers inherited rule parameters and lookahead.
`TestTransparentCaptureBoundaryDiagnostic`,
`TestHostOperandDefiningModuleScope`,
`TestResolvedExternalBindingsCheckedByGenerate`, `TestUnknownTokenKind` and
`TestRootlessFrontendActivationCompatibility` cover the host-boundary, resolved
scope, API binding, lexer-sentinel and frontend-compatibility regressions.

## Implemented coverage and limits

Standalone generation supports the modern grammar's classes (ranges, Unicode
general-category and property classes `\p{Name}` lowered to
`core.UnicodeTables(unicode.<Name>)` via the same `fragments.UnicodeTable`
mapping used by frontend and ByteScan validation, union, complement, Unicode
folding `i`, ASCII-only folding `ascii:`, and references), lexical strings
(including `\xHH` and `\uHHHH` scalar escapes, Unicode-folded `i"..."`, and
ASCII-folded `ascii:"..."`) and groups, sequence,
choice, counts, tokens, skips, nodes, single-token positive `&` and negative `!`
lookahead predicates (lowered to LeafKit `p.At`/`p.Not`, contributing zero
consumption in recursion, `expr` atom, repetition, and `exactToken` proofs), `expr` operator-precedence declarations
(compiled to LeafKit `p.Expr` with `Prefix`, `Infix` `Left`/`Right`/`NonAssoc`,
and `Postfix` with optional `Tail`), consuming direct and mutual recursion,
[directly recursive lists](#directly-recursive-list-lowering), captures, imports
and roots. Host generation
supports node and `expr` expressions, token/node external operands (with
`Operand.Pattern` / `LiteralPatterns` for `expr` matchers), opt-in
`defaultRules`, and node/expr/root references;
lexical declarations (including `skip`) in its validation closure produce an explicit diagnostic.
Host lexers remain host-owned. Generated operator and `defaultRules` node kinds
emit untyped string literals assignable to `tree.Kind`, so host mode never
reserves the `tree` import alias or collides with host parameters named `tree`.

Exact repetitions are restricted to 0..1000, interpreted as decimal regardless
of leading zeros. Before rendering, the backend constructs the same pinned
ByteScan core combinators for every lexical declaration in the validation
closure. ByteScan rejects compositions exceeding 65,536 instructions, including
some nested repetitions whose individual counts are within range. Constructor
failures become defining-expression diagnostics before output is replaced;
`TestByteScanCompositionDiagnostic` and the CLI preservation test cover this
limit. A lexical `{0}` is lowered to an empty matcher before its dead operand
is constructed, while the full structural checks still apply inside it.
`TestZeroCountSkipsLexicalConstruction` compiles this case and checks recognition;
the CLI counterpart checks successful generation. Nullable tokens and skips, nullable `expr` atoms (atom consumption must be provable
from Prosa syntax, so opaque external `node` operands — whose static minimum token
count is 0 — cannot serve alone as an `expr` atom), direct captures inside `expr`
declarations (wrap captured fields in a named `node` rule instead), lexical recursion, zero-progress node recursion,
possibly non-consuming node repetition and nested captures are rejected at their
source locations (and captures of an `expr` rule account for the bare atom's
direct-value cardinality alongside operator reductions). When an `expr`
declaration is selected directly as a standalone entry point, the generated
`Parse` wraps it in a root node while keeping the emitted rule function itself a
reusable `p.Expr` rule. Both standalone consuming node/root recursion and the rootless
recursive host slice are specified below. See
[choice configuration](#choice-configuration) for global options and binding
overrides. Parser work uses finite LeafKit default limits. Standalone consumers
can specify [independent limits](#input-scanner-and-parser-limits) and opt into
[scoped recovery](#structured-diagnostics-and-scoped-recovery). Streaming
sessions, concrete generated struct types and a stable generated API across
Prosa revisions remain outside the generator contract.


## Consuming recursion (standalone and rootless host)

Direct and mutual consuming node, `expr`, and root recursion is supported in standalone mode
(both rooted `language`/`root` entries and rootless `-select` fragments) and
in rootless host-bound fragments (`node`, `anyof`, and `expr`). Recursive rooted host (`language`/`root`)
grammars and parameters or arguments on recursive host cycle members
produce defining-expression diagnostics before output changes. Existing acyclic
standalone and host constructors, including parameters, remain supported.
Import cycles remain frontend errors; lexical recursion (`class`, `pattern`,
`token`, `skip`) remains unsupported.

`validateRecursion` builds finite declaration graphs. It computes guaranteed
consumption by a monotone fixed point: a sequence consumes if a required child
consumes, a choice only if every branch consumes, optional/star never guarantee
progress, a positive exact count inherits its operand's guarantee, and an `expr`
declaration inherits its `atom`'s consumption guarantee (operator prefixes and
postfix tails always consume their operator token before entering recursive
operands or tails, so only `atom` contributes zero-progress prefix edges). In
standalone mode, both non-empty named `token` declarations and node string
literals prove one token of progress. In host mode, the backend's default
`p.Tok(p.Word(literal))` and external `token` operands declaring a single-token
`pattern` whose emitted `rule` is a direct `p.Tok(<pattern>)` call prove one
token of progress; arbitrary Go expressions (literal overrides, external `node`
operands, `token` operands without `pattern`, and `token` operands whose `rule`
is not a direct `p.Tok(...)` call such as `p.Opt(p.Tok(...))`) contribute zero
guaranteed progress.
Internal references inherit the computed guarantee. Every traversable cycle must
contain a guaranteed token take before re-entry: cycles in the graph of
references reachable through nullable prefixes are rejected. A mutual cycle can
have a non-consuming edge when another edge necessarily consumes. Exact-zero
operands contribute no progress edges; references and structure inside them
still receive validation. References following nullable or exact-zero terms
remain reachable. The analysis includes every alternative regardless of host
guards or choice priority. It does not infer semantics from Go code.

In standalone mode, node/expr/root references emit `p.Ref` and `Grammar().Rules`
registers every emitted rule constructor automatically (`TestStandaloneRecursionRuntimeAndErrors`,
`TestSkipTriviaRuntimeAndSpans`, `TestSkipTriviaTieBreakingAndErrors`,
`TestChoicePolicyLongestAndCompatibility`, `TestExprStandaloneRuntime`,
`TestExprHostPatternBindings`, `TestDefaultRulesHostBindings`,
`TestExprZeroProgressRejected`). In host mode, recursive constructors
return finite LeafKit rules containing `p.Ref` links to registered declarations and
the generator adds `<Prefix>RegisterRules(rules map[string]p.Rule) error` (default
`ProsaRegisterRules`). Call it on the host grammar's rule table before
`p.Configure`. It installs the selected rule and every parameterless declaration
in its closure under stable names equal to their generated constructor names,
including flattened module names, so shared non-recursive declarations also use
`p.Ref` instead of expanding exponentially across callers (acyclic host fragments
without recursion omit `<Prefix>RegisterRules` and remain unchanged). Names do not contain absolute paths. Registration checks
all names before insertion: nil maps and any existing key, including a previous
registration, fail without changing the map. Use a distinct prefix for separately
generated fragments that share names. Concurrent mutation of the host map is
unsupported. The registration function's Go name, its identifiers `rules`, `names`,
`generated`, `name`, `entry`, `fmt`, and the predeclared `string`, `error`, `nil`
are reserved generated constructor names when that entry point is emitted.
Conflicts produce defining-expression diagnostics before output changes; choose
a different prefix. Emitted host import aliases matching the synthesized registration function name
are rejected for the chosen prefix. Aliases `string`, `error`, and `nil` are also reserved in
recursive output, because they shadow the registration API's predeclared names;
acyclic output keeps accepting these aliases. The standard `fmt` import is also
reserved for registration.
Acyclic constructors remain direct
calls; callers of a recursive constructor must still register its dependencies.
If the selected entry is acyclic and parameterized but depends on recursive
rules, the registration signature additionally takes `entry p.Rule`: pass the
already constructed selected entry, for example
`ProsaRegisterRules(rules, ProsaEntry(inherited))`. Recursive-cycle members
remain parameterless, so their table is always finite.

Token-invariant and transparent-child analyses solve declaration intervals to a
finite, traversal-independent fixed point per measurement mode and operand.
Lower bounds start at zero and saturate at two: validation distinguishes only
zero, exactly one, and more than one. Upper bounds start at unknown and remain
conservative across recursion. Syntax evaluation reads these declaration bounds
without expanding references. Each proof builds temporary bounds only for
reachable declarations that its mode actually expands. Constant-operand modes
(children, aggregate tokens and lexical width) reuse completed declaration
proofs across capture sites. Identity-specific token queries retain only their
scalar results, so distinct tokens do not each retain an unrelated whole-program
table. Resolved declarations are indexed once per generation instead of using
repeated linear lookups.
Shared recursive alternatives therefore have bounded work and no active-stack
cache can change a later proof. Some recursive invariants still cannot be proved
conservatively. A recursive transparent operand may fail an exact direct-child
proof; give it a concrete slot/kind boundary when capturing it. Existing trusted
external token counts for acyclic `exactToken`, `requiredTokens` and repetition
validation are unchanged; these counts are separate from the stricter recursion
progress proof.

The [runnable calls example](../../examples/calls/run.sh) supplies a scalar base
case and default punctuation. `TestRecursiveCalls` generates it through both the
CLI and API, compiles the CLI output with concrete `FunctionCall`/`Scalar`
builders and checks `f()`, `f(g, g())`, and `f(g(x), y)`. Its ordered choices use
lookahead 2 because a scalar and a call share their first name token. On pinned
LeafKit v0.1.1 spans are half-open byte reduction spans, which can include leading
whitespace: nested `g()` in `f(g, g())` is `[4,8)` with name `[5,6)`; scalar `y`
in `f(g(x), y)` is `[7,9)` with token `[8,9)`. The inner call is `[2,6)`, its
name `[2,3)`, and scalar `x` and its token `[4,5)`. Empty argument lists stay
empty. These are not trivia-trimmed downstream syntax spans.

The host owns parser limits. LeafKit's zero-valued `p.Limits` selects finite
defaults; the example uses `Depth:256, Steps:100000`. Limit exhaustion and
malformed input return an error and no tree. The fixture checks missing `)` in
`f(g(x`, successful repaired `f(g(x))`, and depth exhaustion with 100 nested
calls at `Depth:32`. `TestMutualRecursiveRuntime` compiles and parses a productive
mutual cycle. `TestRecursiveProgressAndBindings`,
`TestRecursiveAnalysesTerminate` and `TestGenerateGoRecursivePreservesOutput`
cover conservative progress, zero-count reachability, changing parameters,
defining-file diagnostics, termination and last-good-output preservation.
Left recursion is limited to [directly recursive lists](#directly-recursive-list-lowering)
in standalone Go. Function evaluation and downstream host wiring are outside
this recursion contract.

Regression coverage: `TestRecursiveSharedAlternativesBounded` generates a
30-node productive ring with shared recursive alternatives under a three-second
analysis bound. `TestDeadChoiceCaptureOperands` compiles and parses the call
fixture with dead exact-zero operands, rejects impossible extra allowed kinds,
and verifies structural validation inside those terms, both inside and around
captures. `TestLegacyDeadCaptureField` preserves an existing fully dead
single-operand field contract. `TestRecursiveBoundsTraversalIndependent` runs
both repetition orders of a productive mutual cycle through the CLI.
`TestRecursiveRegistrationImportAliasPreservesOutput` checks an early alias
diagnostic and output preservation; `TestAcyclicPredeclaredImportAlias` compiles
the acyclic control.
`TestRecursiveRegistrationReservedNamePreservesOutput` rejects a constructor
that would shadow registration's map parameter and preserves prior CLI output.


`TestDeadCaptureEnclosingQuantifiers` compiles live-choice and legacy-only dead
fields under star, plus, optional and exact counts, rejecting extra dead kinds
and invalid structure. `TestRecursiveRegistrationEntryAliasPreservesOutput`
checks the synthesized function/import namespace with default and custom
prefixes. `TestDistinctTokenProofMemory` bounds retained proof memory for 3,000
disconnected exact-token contracts; the mutual-order and shared-ring regressions
remain active.


`TestMixedLiveDeadLegacyBindings` compiles unchanged legacy structural bindings
and precise explicit-set forms across six quantifiers, checks CLI generation
and identical emitted rules, and rejects an incorrect explicit-set list shape.
`TestSharedTransparentProofsBounded` checks 2,000 captures sharing a 2,000-rule
transparent chain within a bounded proof campaign, while the distinct-token
memory regression prevents retaining a graph per operand identity.

## Directly recursive list lowering

`lowerRecursiveLists` recognizes the [two-arm list shape](grammar.md#directly-recursive-lists)
on resolved standalone expressions. It constructs a private rule body with the
base followed by zero or more separator/item tails. The ordinary recursion and
capture checks run over that body, including other cycles reached by the item.
Host-bound list lowering and other left-recursive shapes are unsupported.

`validateListBoundaries` starts from whole-input EOF at the effective entry.
It analyzes the parser call graph reachable from that entry. For each reachable
list separator, the proof builds equations for possible empty successes and
possible first token takes matching the separator. A prefix fact becomes true
at most once and propagates along its outgoing dependencies. Sequences
propagate the check through nullable terms. Alternatives contribute every
structural arm, and a repeated operand can be followed by another iteration.
An exact zero count adds no reachable calls. Positive and negative lookahead
consume no tokens. A quoted parser literal matches by exact token text. A named token
matcher is tested on the complete separator spelling with the pinned
ByteScan combinators. If the matcher can produce that spelling in isolation,
the analysis treats it as an overlap even if another registered matcher could
win at runtime.

The proof passes the possible continuation through rule references until every
reachable rule and continuation state has been checked. It treats the implicit
operator continuations inside `expr` as potentially overlapping. A list use
whose continuation may take the separator fails generation at that reference.
These bounds cover the generated selected entry's normal recognition. Optional
syntax repair and consumer changes to the emitted LeafKit grammar can introduce
transitions outside that proof.

`TestRecursiveListBoundaries` covers direct and nested shared separators,
nullable and repeated callers, named-token overlap, and entry overrides.
`TestGeneratedRecursiveLists` verifies both choice policies against independent
fields and byte spans, using explicit repetition as a control. Its fixed-split
control accepts `a,b` with one list item and a caller item, while the equivalent
unfenced greedy expression loses that reading.
