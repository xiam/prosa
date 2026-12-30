# Generate Go parsers

Generate a parser for the runnable Assignments grammar from the repository root:

```sh
mkdir -p build/assignments
go run ./cmd/prosa generate-go \
  -in examples/assignments/assignments.prosa \
  -out build/assignments/parser.go -package assignments
go test ./gogen -run TestAssignments -count=1
```

Add the generated file to a Go module with ByteScan v0.7.0 and LeafKit v0.1.1.
Use `assignments.Parse("input", "x=12,y=x")` to get a `File` AST root. Its
`Fields["items"]` holds two assignment nodes; each node has token captures
`name` and `value`. Invalid input returns an error. Whitespace and comments are skipped automatically
when declared with `skip Name = <lex_expr>` (while preserving exact UTF-8 byte
spans on remaining tokens), or consumed explicitly when declared as `token`.
Standalone grammars also support consuming direct and mutual node/root
recursion. A parser literal under `{0}` still adds a scanner matcher.
See [resolution and matching](specs/grammar.md#resolution-and-matching) for examples.

Regenerating replaces the selected
output file deterministically; edit the `.prosa` source or generator templates,
then regenerate.

For standalone parsing, ensure the selected grammar supplies at least one
token, skip or inline literal matcher. Generation can succeed without one,
but both `Tokens` and `Parse` then return
[`bytescan.ErrNoRules`](specs/grammar.md#failure-categories) on empty input.

Generate the multilingual [Recognition example](../examples/recognition/recognition.prosa)
to inspect how named tokens and skipped whitespace compete.

```sh
mkdir -p build/recognition
go run ./cmd/prosa generate-go \
  -in examples/recognition/recognition.prosa \
  -out build/recognition/parser.go -package recognition
```

With `recognition.Tokens("input", "猫 東京  230")`, inspect the original text
and half-open byte spans of the significant tokens. With `Parse`, the
`word` and `serial` fields contain `東京` and `230`. See the
[recognition traces](specs/grammar.md#worked-recognition-traces) for the
token stream and nearby inputs that are rejected.

## Generate a directly recursive list

In a standalone grammar, use the same item and optional field name in both
arms. Use a literal separator that the caller cannot take immediately after
the list.

```prosa
language Names

token Name = [a-z]+

node List = List "," Name->items | Name->items

root Entry = List->list ";"
```

Generate this grammar with `prosa generate-go` as above. Parsing `a;` gives
one `List` under `Fields["list"]`. Parsing `a,b;` gives a single list node
with two token values in its `items` field. The parser rejects `a,b,;`.
A bare list can also be the selected whole-input entry. See the
[directly recursive list contract](specs/grammar.md#directly-recursive-lists)
for supported captures, caller boundaries and byte spans.

## Report diagnostics and recover one field

For a standalone parser, pass `ParseOptions{}` to `ParseWithDiagnostics` to
get structured lexical and syntax diagnostics. Supply a `RecoverySite` to
enable repair at one named token capture. This record grammar synchronizes
at a semicolon or when it reaches EOF.

```prosa
language Records

token Word = [\p{L}]+
token Equals = "="
token Separator = ";"

node Record = Word->key Equals Word->value

root File = Record->records (Separator Record->records)*
```

The following call uses a `records` package generated from that grammar.

```go
result, err := records.ParseWithDiagnostics("input", "色=;x=y", records.ParseOptions{
    Recovery: &records.RecoverySite{
        Production: "Record",
        Field:      "value",
        SyncToken:  "Separator",
    },
})
```

Check `err` for configuration, resource, and construction failures. Check
`result.Diagnostics` for problems in the input. This call retains the key
`色` and the whole second record. It omits the first `value` and reports a
missing-value diagnostic with offending span `[4,5)` and empty repair span
`[4,4)`. Set `AtEOF: true` with an empty `SyncToken` to scan only to EOF.
See the [recovery contract](specs/go-generation.md#structured-diagnostics-and-scoped-recovery)
for eligible captures and the result fields.

## Bound generated scanning and parsing

Set `ScanLimits` to restrict the supplied string and the size of each open
token. Set `parser.Limits` to control LeafKit's work and replay distance.
This example uses the generated `records` package above, the `errors` package,
and `github.com/xiam/leafkit/parser`.

```go
result, err := records.ParseWithDiagnosticsAndScanLimits("input", "x=éé", records.ParseOptions{
    Limits: parser.Limits{Steps: 1000, RetainedBytes: 64},
}, records.ScanLimits{MaxInputBytes: 64, MaxTokenBytes: 4})
var exhausted *records.LimitError
if errors.As(err, &exhausted) {
    // Use exhausted.Stage to identify input, scanner or parser exhaustion.
}
```

`éé` occupies four bytes. With `MaxTokenBytes: 3` the same call returns a
`LimitScanner` error. A tentative longer token match can also exhaust the
byte allowance while the scanner decides between candidates. `TokensWithLimits`
applies the scan settings for callers that only need tokens. Zero scan limits
leave scanning unbounded and zero parser limits select LeafKit defaults.
Generated parsers still buffer all significant tokens before parsing.
Use `MaxInputBytes` to reject oversized strings before token materialization.
See the [resource limit contract](specs/go-generation.md#input-scanner-and-parser-limits).

## Read ambiguous alternatives (`anyof`)

When a rule is declared with `anyof`, a single surviving reading produces an
ordinary node of that kind, while two or more surviving readings produce a
`tree.KindAmbiguity` (`leafkit:ambiguity`) node whose `Children` are the
surviving readings and whose `Fields` map is empty. Always check `Info().Kind`
before reading `Fields`:

```go
root, err := statements.Parse("input.txt", "T * x;")
if err != nil {
    return err
}
stmt := root.Fields["statement"][0].Node
var readings []*statements.Node
if stmt.Info().Kind == tree.KindAmbiguity {
    readings = stmt.Children
} else {
    readings = []*statements.Node{stmt}
}
for _, r := range readings {
    // Each reading carries its own captures (e.g. type/name vs left/right).
    _ = r.Fields
}
```

When surviving readings end at different positions, `Parse` and
`ParseWithDiagnostics` can return a `tree.KindAmbiguity` node directly as the
root, with the grammar-root readings in `Children`. Because readings can share
child nodes, treat returned nodes as read-only and never mutate them in place.
Set `ParseOptions.Limits` when parsing untrusted or highly ambiguous inputs.

### Keep readings with host bindings

With `-bindings`, give each `anyof` declaration a rule binding with `slot` and
`kind`, either in `rules` or through `defaultRules` without
`transparent: true`. A host token source and host `guard` predicates can then
decide what each token is from host data while every reading is kept:

```json
{
  "operands": {"Word": {"kind": "token", "rule": "p.Tok(p.Kind(\"word\"))", "pattern": "p.Kind(\"word\")"}},
  "defaultRules": {},
  "rules": {
    "Head": {"slot": "\"Head\"", "kind": "\"Head\"", "guard": "classIs(\"Head\")",
             "fields": {"w": {"operand": "Word", "shape": "required"}}}
  }
}
```

For `anyof Group = Core->core Phrase->phrase | Core->core`, the generated rule
is `p.Choose(p.ChoiceSpec{Policy: p.All, Slot: "Group"}, p.Make("Group", "Group", ...), p.Make("Group", "Group", ...))`.
A `guard` on the `anyof` binding wraps each alternative's `p.Make`, so it
accepts or rejects one reading at a time. A guard reads the node's tokens with
`v.Parts.Tokens("")`. Give a recursive host token operand a `pattern` and a
direct `p.Tok(...)` rule so recursion progress can be proven.

Prosa emits only rule functions in host mode. The host supplies
`Builders.Ambiguity` (LeafKit substitutes a default only for `tree.Node`),
handles a `leafkit:ambiguity` root from `Run` when readings end at different
positions, and keeps `anyof` productions and productions reachable from them
out of its own recovery sites. See the
[host contract](specs/go-generation.md#ambiguous-declarations-anyof).

## Check prefix-sharing alternatives

Run both standalone policies and the two-token host binding on the
[choice examples](../examples/choices/choices.prosa).

```sh
go test ./examples/choices -run TestChoiceTraces -count=1
```

Default `first` commits to the assignment arm as soon as it consumes
`color`, so `Statement` rejects `color()`. Generate with
`-choice-policy longest` to select the locally successful call arm. Try the
same policy on the example's `Suffix` rule. It takes the longer arm and
then fails before the closing parenthesis, where `first` succeeds through
the shorter arm.

In a host binding, set `"choicePolicy": "first", "lookahead": 2` on the
rule to let it fall through after accepting one token and failing. The
[example binding](../examples/choices/choices.bindings.json) sets this
explicitly for `Statement` and through `defaultRules` for `Suffix`.
Inspect the retained field slices to see what survived the choice. The
example checks missing optional captures and verifies the order of collected
items. The host binding marks both fields in the equal-length `Tie` choice
optional. Parsing `color` always fills `first`. See the
[token traces](specs/grammar.md#node-choice-and-commitment) and
[option precedence](specs/go-generation.md#choice-configuration).

## Compose a host rule

Rooted grammars and rootless fragments can bind external host tokens, AST
builder slots, predicates, and capture contracts through a JSON binding file
(see [examples/calls/call.bindings.json](../examples/calls/call.bindings.json)
for a runnable recursive fragment, or the shared-fragment host-binding test
fixtures under `gogen/testdata/hostbindings/`).

Run the host-binding regression suites to verify rooted `-entry-rule`
composition, shared imported fragments, and defining-file consumption
diagnostics:

```sh
go test ./gogen -run 'TestSQLHostAndFragmentBindings|TestSQLConsumptionDiagnostics' -count=1
go test ./cmd/prosa -run TestGenerateGoSQLValidation -count=1
```

A self-contained rootless fragment such as
[examples/fragments/count.prosa](../examples/fragments/count.prosa) (which
declares its own tokens) can generate a complete selected node parser without a
binding file:

```sh
mkdir -p build/count
go run ./cmd/prosa generate-go -in examples/fragments/count.prosa \
  -select Count -out build/count/count_gen.go -package count
```

For a host-bound rootless fragment without Prosa lexical declarations (such as
`node Count = Number` saved as `build/host_count.prosa`), supply a binding file
`build/count.json`:

```json
{
  "operands": {"Number": {"kind": "token", "rule": "p.Tok(p.Kind(\"Number\"))"}},
  "rules": {"Count": {"exactToken": "Number"}}
}
```

```sh
mkdir -p build/host-count
go run ./cmd/prosa generate-go -in build/host_count.prosa \
  -select Count -out build/host-count/host_count_gen.go -package hostcount -bindings build/count.json
```

Use a distinct `prefix` when combining multiple generated fragments into one
host package.

## Generate pure ByteScan lexical matchers (`-lexical-only`)

For lexer-only consumers that do not import LeafKit, pass `-lexical-only` on a
metadata-free rootless lexical fragment containing only `class`, `pattern`, and
`token` declarations:

```sh
go run ./cmd/prosa generate-go -lexical-only \
  -in rules.prosa -out rules_gen.go -package mylexer
```

This emits only `Prosa<Name>() core.Class` and `Prosa<Name>() scan.Rule`
constructors with zero `leafkit/parser` or `leafkit/tree` imports, emits
`prosaFold` only when a Unicode-folded class expression (either `i[...]` or a
folded class literal like `class Folded = i"a"`) emits a call to `prosaFold`,
emits `prosaASCIIFold` only when an ASCII-folded class expression (either
`ascii:[...]` or `class Folded = ascii:"a"`) emits a call to `prosaASCIIFold`,
and imports `"unicode"` only when the emission closure lowers a Unicode class
(`\p{Name}` -> `core.UnicodeTables(unicode.<Name>)`) or `prosaFold`.
Unicode-folded pattern/token literals (`i"..."`) lower to
`core.LiteralIgnoreCase`; ASCII-folded pattern/token literals (`ascii:"..."`)
lower directly to pure ByteScan `core.Rune(core.RuneSet(...))` / `core.Literal`
/ `core.Sequence` matchers without `"unicode"` or `core.LiteralIgnoreCase`, and
ASCII-folded classes (`ascii:[...]` / `ascii:"a"`) lower to `prosaASCIIFold`
without importing `"unicode"`.
Use `\xHH` / `\uHHHH` scalar escapes to express control-character ranges
visibly, and `\p{Name}` (such as `\p{L}`, `\p{Nd}`, `\p{Nl}`, `\p{Mn}`,
`\p{Mc}`, `\p{Pc}`, `\p{Other_ID_Start}`, `\p{Other_ID_Continue}`) for standard
Unicode general categories and properties.

Call the constructors and register their rules with the host's ByteScan
scanner. Registration order settles equal-length matches. The host manages
input validation, public token kinds and trivia filtering.

Bind inherited host rules explicitly. For `root Name = InheritedName | QuotedName`,
the external `InheritedName` can have kind `node` and rule expression `inherited`.
Bind Name's `parameters` to `[{"name":"inherited","type":"p.Rule"}]` and
`arguments` to `["inherited"]`; the resulting `ProsaName(inherited p.Rule)` can
extend `g.Rules["name"]`. Use a rule's `lookahead` for alternatives sharing a
prefix. The [exact binding contract](specs/go-generation.md#typed-host-bindings)
also covers guards, literal overrides, `expr` operator `pattern` /
`literalPatterns` matchers, opt-in `defaultRules` for large generated host
grammars, slots and imported declaration selectors.
Give every host rule containing captures a `slot` and `kind`; transparent rules
are limited to capture-free composition. Generation checks ByteScan composition
limits before writing output, in addition to the count limits.

## Require captures for host operands

To prevent a host rule from consuming a value that its AST builder would drop,
add an opt-in requirement to that rule's JSON binding:

```json
"requireDirectCaptures": ["shared/count.prosa#Count"]
```

[examples/calls/call.bindings.json](../examples/calls/call.bindings.json)
enables `requireDirectCaptures` on `FunctionCall` for `CallName`,
`FunctionCall`, and `Scalar`, and the fixtures under
`gogen/testdata/hostbindings/` exercise file-qualified shared imports. Adding a
bare uncaptured occurrence fails at that reference before replacing the output,
even if a captured occurrence is still present. Any declared matching field is
valid: alternative branches may capture the operand into `first` or `count`,
with both fields declared optional. Use the exact
[binding contract](specs/go-generation.md#typed-host-bindings) for operand
selectors, groups, quantifiers and compatibility rules:

```sh
go test ./gogen -run 'TestDirectCapturesSQL' -count=1
go test ./cmd/prosa -run TestGenerateGoDirectCapturePreservesOutput -count=1
```

Use unqualified names for external node operands and uniquely referenced
internal operands, and file-qualified selectors (`path/file.prosa#Decl`) when a
rule references two internal operands with the same unqualified name. Enable
only the designated operands in each rule. Bindings that omit
`requireDirectCaptures` keep the previous behavior.

## Pin the generator for regeneration

Use a reviewed full Prosa commit SHA, not a moving branch. Record that SHA
beside the consuming project's generation command. From a local Prosa checkout,
install the exact reviewed revision into a caller-owned tool directory:

```sh
# Set these to the reviewed commit and absolute, caller-owned directories.
PROSA_REV=FULL_REVIEWED_40_CHARACTER_COMMIT_SHA
PROSA_SOURCE=/absolute/path/to/prosa
PROSA_INSTALL_SOURCE=/absolute/path/to/detached-prosa
PROSA_BIN=/absolute/path/to/project/tools/bin

git -C "$PROSA_SOURCE" worktree add --detach "$PROSA_INSTALL_SOURCE" "$PROSA_REV"
(cd "$PROSA_INSTALL_SOURCE" && GOBIN="$PROSA_BIN" go install ./cmd/prosa)
"$PROSA_BIN/prosa" generate-go -in grammar.prosa -out parser_gen.go -package parser
```

Keep `go.mod` and `go.sum` from that exact checkout. Installation uses the pinned
module dependencies; the generated consumer needs ByteScan and LeafKit but no
Prosa runtime dependency. Run generation twice and compare before committing
regenerated files in a consuming project. `make check` exercises deterministic
regeneration, generated package compilation, captures and contract diagnostics.

See [coverage and limits](specs/go-generation.md#implemented-coverage-and-limits)
before choosing a grammar. Use `prosa check` with the same `-in`, `-select`,
`-entry-rule`, `-bindings`, and `-choice-policy` flags to validate without writing an output file.

## Nested calls in a rootless host

Run the concrete host example from the repository root:

```sh
examples/calls/run.sh 'f(g(x), y)'
```

It generates the selected `FunctionCall` fragment through the CLI into
`build/calls`, compiles it with the host scanner/builders and prints
`f: 2 arguments`. The scalar branch supplies a productive base case. Its
binding uses `"fieldOperands": {"arguments": ["FunctionCall", "Scalar"]}`
alongside `"fields": {"arguments": {"shape": "list"}, ...}`. The resulting list holds actual call and scalar children in order;
grouping adds no node. Name tokens have two-token lookahead so `g` and `g()`
select different alternatives.

Before configuring LeafKit, install the generated recursive rules into the
host table:

```go
rules := map[string]p.Rule{"entry": ProsaFunctionCall()}
if err := ProsaRegisterRules(rules); err != nil {
    return nil, err
}
```

Register once per table. Existing names cause an error before insertion; choose
a distinct binding prefix when composing independently generated fragments.
In recursive host fragments, `ProsaRegisterRules` installs every parameterless
rule in the closure so shared helpers use `p.Ref` rather than expanding
exponentially, and external `token` operands with a single-token `pattern`
whose emitted `rule` is a direct `p.Tok(...)` call prove host recursion progress.
The example configures finite depth/work limits and preserves LeafKit v0.1.1
reduction spans, including leading whitespace on nested reductions. Host token
spans remain separate. See the [exact recursion contract](specs/go-generation.md#consuming-recursion-standalone-and-rootless-host)
for supported modes, progress guarantees, spans and limits.
