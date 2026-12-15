# Prosa frontend

The `fragments` package reads and resolves the Prosa grammar in
[grammar.md](grammar.md) using ByteScan and LeafKit. The `prosa check`,
`prosa link`, and `prosa generate-go` CLI commands consume this package.

## Reader

`Read(source, input)` reads one UTF-8 grammar-source snapshot without
filesystem discovery. Before scanning, `tokenize` rejects malformed UTF-8
with a diagnostic at the first invalid byte. It then uses handwritten
ByteScan rules for identifiers, integers, revision numbers, strings, Unicode
class atoms (`\p{Name}`), comments, ASCII layout, punctuation and arrows. Keywords are whole identifiers. The fold prefix is
recognized only when `i` touches a quote or opening bracket, and the ASCII fold
prefix is recognized only when `ascii:` touches a quote or opening bracket. Strings accept
exactly the escapes listed in the grammar. Physical newlines delimit
declarations; only an outer braced declaration body joins physical lines.
Exact-repeat braces do not join an unbraced declaration. Comments, strings, and
Unicode class atoms do not contribute braces.

`grammar` handwrites LeafKit productions for declarations, class members,
lexical and node expressions, suffixes and captures. LeafKit recognizes the
complete token stream and builds `Syntax` nodes. Choices commit after their
distinguishing token (`First`), preserving failures inside declarations without
constructing a generalized parse forest. No regular expression reads
modern definitions. Each node retains its directly owned tokens and ordered
children. `Info().Span` is the LeafKit recognition span, which may include
preceding layout; `Span()` excludes that layout. Spans are half-open UTF-8 byte
offsets carrying the supplied source ID. `Definition.Source` preserves the
original bytes. Formatting and comments are not reconstructed from the AST.
Self-hosting these reader rules from a Prosa description is future work.

Parser work remains finite. The default LeafKit limits are 10,000,000 steps,
65,536 stack frames, 262,144 token-free moves, 1,024 virtual tokens and 16 MiB
replay distance from LeafKit's active replay floor to its next read.
The reader tokenizes the full snapshot before applying these parser budgets;
`syntaxSource.DiscardBefore` does not release the snapshot or token array.
`RetainedBytes` therefore does not limit the total snapshot size or tokenizer
memory. `ReadWithLimits` and `Compile` with `Options.Limits` accept
explicit finite LeafKit limits; zero fields select the defaults. Limit failures
retain `parser.ErrLimit` for `errors.Is`. These are operational budgets rather
than a declaration-count limit; the default admits the 5,000-declaration
regression fixture. Larger or more deeply nested grammars may need larger
caller-selected budgets.

## Files and resolution

`Link(path, external)` canonicalizes paths through filesystem symlinks, reads
one `Definition` per canonical filename, and resolves imports relative to the
importing file. `Program.Files` lists the entry followed by depth-first imports
in written order, visiting each canonical file once. Each definition has a
`definition-file` root independent of a grammar `root` declaration. An
`Import.Target` points to that canonical definition root. Imports have their
own defining-file spans; their targets retain their own source IDs. The roots
and imports implement LeafKit's `tree.Node` interface and support DAG traversal.

The linker validates metadata, one entry root, duplicate declarations and
namespaces, reference scope and declaration kinds, class scalars/ranges,
supported Unicode class names and nonempty node literals. It checks every parsed declaration, including unused
fragments. Import aliases are private to their defining file. Import cycles
are rejected before publishing a program. `Diagnostic` identifies the defining
source, physical line and byte position; an imported failure also includes the
importing location when the failure occurs during discovery. Import context
wraps the original error, so `errors.As` retains the defining `Diagnostic`.
ByteScan/LeafKit configuration or resource failures remain ordinary Go errors.
Filesystem failures from both explicit and extensionless import discovery retain
`*fs.PathError` and their `errors.Is` identity. Invalid import paths and missing
or ambiguous candidates remain source diagnostics at the import site.

The root and all entry tokens and skips activate their transitive dependencies.
`Declarations` contains active declarations; `ValidationDeclarations` additionally
includes inactive entry declarations and their dependencies. `AllDeclarations`
retains every parsed declaration. Imported `skip` declarations are validated
but remain inactive because no declaration may reference a `skip`. Backend semantic checks, including nullable
matchers, recursion, capture cardinality and host binding compatibility, are
separate from reader/linker validation.

## Generator handoff

Each `Declaration` carries its original file/name, canonical `Identity`, source
`Span`, physical `Line`, declaration `Kind`, flattened spelling `FlatName`,
resolved `Expression` and `Active` flag. `Program.Lookup` maps an identity to
its canonical declaration. A reference's `Identity` is the declaration's
canonical filename and original name, independent of flattened collisions.
External references have an empty identity file, `External = true` and the
exact kind supplied in the external map. Only class, pattern, token, node and
root kinds are accepted where permitted by the grammar.

`Expr.Kind` is a typed tag for literal, scalar, range, Unicode class
(`unicode-class`), reference, choice,
sequence, group, inline class, complement, fold, ASCII fold (`ascii-fold`), optional, zero-or-more,
one-or-more, exact repetition, capture, single-token lookahead predicates
(`lookahead-pos`, `lookahead-neg`), or operator-precedence expression nodes
(`expr-body`, `expr-atom`, `expr-prefix`, `expr-infix`, `expr-postfix`). `Children` preserve operand order.
Literals and scalars have decoded `Text`; a Unicode class's text is its
validated case-sensitive category or property name (`UnicodeTable` exposes the
shared table mapping); a capture's text is its field name.
`Exact.Count` retains the exact unsigned decimal digits as a string, including
leading zeros, without a machine-sized numeric conversion. Operator nodes carry
`Power` (exact unsigned decimal digits), `Assoc` (`left`, `right`, or `nonassoc`
for infix), optional `OpKind`, their operator matcher (`token` reference or
non-empty literal) as `Children[0]`, and an optional postfix tail expression as
`Children[1]`. A backend applies
its own supported numeric bound. References retain a
resolved identity, kind, external flag and source span. Suffix nodes wrap their
operand. Choice and sequence nodes remain present for a single alternative or
term, so consumers do not infer grouping from source strings. Group and inline
class nodes preserve their boundaries. Source spans always refer to the
original defining file, before rewriting qualified references.

`Program.Tokens` lists active `token` identities in precedence order.
`Declaration.TokenOrder` gives the corresponding zero-based position, or -1
for other declarations (including `skip`) and inactive tokens. A backend
reproducing the standalone lexer uses the emitted `token` and `skip`
declarations in written file and declaration order to place them in the same
precedence list. The Go backend derives that list in `gogen.Generate`; its
emission closure can differ from frontend activation for an explicit selection.
See [standalone tokenization](grammar.md#resolution-and-matching) and
[Go emission rules](go-generation.md#inputs-ownership-and-selection).
The emitter consumes the typed expressions, canonical identities and
activation results directly. It can use them without parsing `Body`.

`CompileFragment(path, selected, external)` selects a named declaration in a
rootless, metadata-free fragment. It validates the same complete import graph,
activates the selected declaration and all tokens and skips declared in that fragment,
and exposes it as `Program.Selected`. `Link` selects the entry root instead.
`Compile(path, Options)` provides the same entry modes with explicit `Selected`,
`External` and `Limits` options. Neither entry mode invents a root declaration.
`Source()` preserves the `link`
command's flattened-source form, rewriting only resolved references and joining
braced bodies; rootless source omits language metadata. It is a compatibility
format, not a lossless printer.

## Acceptance evidence

`TestLink`, `TestInvalid` and the existing import regression suite cover
flattening, invalid inputs, namespace boundaries, inactive validation scope and
filesystem behavior. `TestDiamondIdentityAndFragmentSelection` proves a diamond
uses the same parsed definition and defining-file spans, validates the composed
LeafKit DAG, compares imported and selected Count expressions, and round-trips
flattened source. `TestTypedExpressionsAndActivation` checks resolved operators,
activation and token order. `TestReaderLocationsAndInvalidInput` and
`TestReaderLayoutAndEscapes` check physical lines, UTF-8, suffix constraints,
string escapes, comments and braced layout. `TestImportedStructuredDiagnostic`
checks that lexical/syntax failures retain their defining structured location
through a chain of imports. The executable
[Count example](../../examples/fragments/example_test.go) uses the same shared
Number/Count host-token boundary used by the Go generator and host-binding examples;
the [Go generator](go-generation.md) consumes this resolved model. `TestLargeGrammarAndExactCounts` checks
5,000 inactive declarations, unchanged active flattening and exact decimal
round trips beyond signed 64-bit range. `TestParserLimitIdentityThroughImports`
checks operational error identity, and `TestSyntaxDiagnosticExactPositions`
asserts later-line, incomplete-reference and second-suffix failure locations.

`TestImportFilesystemErrorIdentity` checks filesystem permission errors for both
import spellings (when the running user cannot bypass permissions).
`TestImportResolutionSourceDiagnostics` retains import-site diagnostics for
invalid paths and missing or ambiguous candidates. `TestSkipDeclarationsAndReferences`
covers `skip` parsing, dependency activation, imported-skip inactivity,
`Source()` round-tripping, reserved keyword enforcement, and invalid reference
rejection. `TestExprDeclarationsAndReferences` covers `expr` syntax,
contextual clause identifiers, `op-match` token restrictions, `expr` keyword
reservation, and `Source()` round-tripping. `TestUnicodeTableMatchesStdlib`,
`TestUnicodeClassParsingCompositionAndRoundTrip`, and
`TestUnicodeClassDiagnostics` cover supported Unicode class table parity,
composition, braced bodies, flattened-source round-tripping, and defining-file
diagnostics (including through imports). `TestASCIIFoldParsingAndRoundTrip`,
`TestASCIIFoldPreservesExistingIdentifiers`, and `TestASCIIFoldDiagnostics`
cover `ascii:` parsing, IR spans, backward-compatible identifier boundaries,
and defining-file diagnostics.
