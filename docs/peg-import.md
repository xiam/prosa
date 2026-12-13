# Import PEG grammars (`pegimport` / `cmd/peg2prosa`)

`pegimport` and the `peg2prosa` CLI mechanically convert PEP 617-style PEG
(`.gram`) grammars into rootless Prosa fragments (`.prosa`), ready-to-use host
token bindings JSON (`-bindings-out`), and deterministic conversion reports
(`-report-out`).

Both `pegimport/` and `cmd/peg2prosa/` are strictly language- and
grammar-neutral (enforced by `yaccimport/neutrality_test.go`): target-language
scanners, indentation tokenizers, keyword reservation tables, and upstream
oracle suites belong exclusively in downstream consumer repositories.

## Quick usage

```sh
peg2prosa \
  -in grammar.gram \
  -verify-sha256 <64-hex-sha256> \
  -select-manifest select_manifest.json \
  -out grammar_gen.prosa \
  -bindings-out grammar.bindings.json \
  -report-out report.json \
  -report-detail full
```

## Supported `.gram` syntax

- Top-level `@directive` headers (`@class`, `@subheader`, `@trailer`, `@header`,
  `@metas`, including triple-quoted multiline bodies), skipped cleanly and
  recorded as neutral metadata.
- `#` line comments.
- Rule definitions `name[Type] (memo):` and bare `name:`, with inline and
  indented `|` alternatives.
- Balanced semantic action `{ ... }` stripping (respecting strings and
  comments) and target capture stripping for both bare (`x=item`) and
  type-annotated (`a[Type*]=item`) captures, without misinterpreting `ident [opt]`.
- PEG operators: ordered choice (`|` and `/`), sequences, grouping `(...)`,
  optionals `[...]` and `item?`, repetitions `item*` and `item+`, gathers
  `sep.elem+` (mechanically desugared to `elem (sep elem)*`), and single-token
  positive `&` / negative `!` lookahead predicates.
- Explicit retention of `~` (cut) and `&&` (forced-error) AST nodes with rule
  and 1-based line anchors.

## Distinct `'...'` vs `"..."` literal categories

PEP 617-style `.gram` grammars distinguish single-quoted (`'...'`) from
double-quoted (`"..."`) literals (commonly reserved vs contextual/soft keywords
in downstream languages). `pegimport` never flattens them:

- Single-quoted literals emit neutral `SQ_*` external token operands and record
  `"literalCategory": "single"` in `Report.LiteralBindings`.
- Double-quoted literals emit neutral `DQ_*` external token operands and record
  `"literalCategory": "double"` in `Report.LiteralBindings`.
- Downstream hosts override `DQ_*` bindings or scanner rules with their own
  contextual matching logic while keeping `prosa` completely language-neutral.

## Unbounded PEG backtracking & choice policy

`peg2prosa` defaults to `-choice-policy first` and emits:

```json
"defaultRules": {
  "choicePolicy": "first",
  "unboundedLookahead": true
}
```

Under `gogen`'s `unboundedLookahead: true` contract (see
[docs/specs/go-generation.md](specs/go-generation.md)), multi-arm choices and
`?` / `*` / `+` quantifiers wrap rollback in
`p.Choose(p.ChoiceSpec{Policy: p.First, Lookahead: math.MaxInt}, ...)` so
partial-prefix misses restore the exact entry mark while preserving PEG
first-arm priority. Passing `-choice-policy longest` emits
`"defaultRules": {"choicePolicy": "longest"}` without `unboundedLookahead`.

## Fail-closed semantics: `~`, `&&`, lookaheads, and left-recursion

- **Cuts (`~`) and forced errors (`&&`):** Reachable `~` and `&&` sites are
  recorded in `Report.UnsupportedCuts` and `Report.UnsupportedForcedErrors`
  with rule name and 1-based source line anchors, setting `compilable: false`
  by default. Callers may either exclude those rules/alternatives via
  `-select-manifest` (`excludeRules` / `excludeAlts`) or explicitly acknowledge
  named sites via `relaxedCutRules` / `relaxedForcedErrorRules` (with required
  `justification`), which records every relaxed site in `Report.RelaxedCuts` /
  `Report.RelaxedForcedErrors` with an explicit notice while keeping any
  unacknowledged site fail-closed.
- **Lookaheads (`&` / `!`):** Single-token/literal lookaheads and pure
  single-token/literal choice helper rules are inlined into Prosa `&(...)` /
  `!(...)` syntax. Multi-token or recursive lookaheads are never silently
  dropped; they are recorded in `Report.UnsupportedLookaheads` with 1-based
  line anchors (`compilable: false`).
- **Left-recursion:** Recursive-first direct left-recursive postfix-tail rules
  (`R: R tail_1 | ... | base_1 | ...` where all recursive arms strictly precede
  all base arms and every base and tail is non-nullable) are mechanically
  lowered to `(base_1 | ...) (tail_1 | ...)*` preserving PEG choice order and
  seed-advance semantics.
  Remaining direct (including base-before-recursive and nullable-base shapes) or indirect
  left-recursive cycles (accounting for nullable prefixes and zero-width
  lookaheads) are reported in `Report.LeftRecursiveCycles` (`compilable: false`).

## CLI flags

| Flag | Meaning |
| --- | --- |
| `-in FILE.gram` | Input PEG `.gram` file. |
| `-out FILE.prosa` | Output rootless Prosa fragment (defaults to stdout). |
| `-verify-sha256 HEX` | Verify exact 64-hex SHA-256 of raw `-in` file. |
| `-roots NAME[,NAME...]` | Comma-separated root rules (defaults to manifest `roots` or first rule). |
| `-select-manifest FILE.json` | Strict JSON manifest (`roots`, `excludeRules`, `excludeAlts`, `choicePolicy`, `relaxedCutRules`, `relaxedForcedErrorRules`). |
| `-augment FILE.json` | Optional neutral `CategoryAugmentation` JSON file (also usable standalone without `-in`). |
| `-augment-sha256 HEX` | Verify exact 64-hex SHA-256 of raw `-augment` file. |
| `-bindings-out FILE.json` | Emit deterministic `gogen.Bindings` JSON for all external and literal tokens. |
| `-report-out FILE.json` | Write deterministic JSON conversion report (`-report` accepted as alias). |
| `-report-detail summary\|full` | Control inclusion of full `retainedRules` / `excludedRules` / `excludedAlts` inventory. |
| `-report-only` | Emit diagnostic report without requiring compilable Prosa. |
| `-choice-policy first\|longest` | Target Prosa choice policy (default `first` with `unboundedLookahead: true`). |
