# Bison/Yacc Grammar Importer (`yaccimport` and `yacc2prosa`)

`yaccimport` and the `cmd/yacc2prosa` CLI convert Bison/Yacc `.y`/`.yy` grammars
mechanically into rootless Prosa grammar fragments (`.prosa`), Prosa host-token
bindings JSON, and structured JSON conversion/coverage reports.

## Architecture & Neutrality

Per the [Language & Grammar Neutrality](specs/README.md#language--grammar-neutrality)
contract, the entire Prosa toolchain (`cmd/`, `fragments/`, `gogen/`,
`yaccimport/`, and `pegimport/`) is strictly language- and dialect-neutral with
zero dialect subpackages or dialect-specific CLI flags. Dialect keyword-table
parsers, scanner-lookahead filters, and upstream grammar oracle suites live
exclusively in downstream consumer repositories, which pass grammar-neutral
`CategoryAugmentation` JSON (`-augment`) and `SelectManifest` JSON
(`-select-manifest`) into `yacc2prosa`:

- **Core neutral package (`yaccimport/`):**
  - `parse.go`: Bison `.y`/`.yy` reader and mid-rule normalization.
  - `convert.go` & `emit.go`: public `Convert` pipeline, `ConvertOptions`,
    `Report`, `ManifestSummaryCounts`, and deterministic `.prosa` emission.
  - `analysis.go`: reachability closure, nullable/empty-only analysis, cycle and
    SCC detection, and zero-progress checks.
  - `list.go` & `list_guard.go`: direct left-recursive list rewriting (unified
    own-tail `L__plus` and continuation-guarded overlapping-suffix `L__with_*`
    lowering under `-choice-policy longest`) and original-grammar LR(1)-closure
    / `FOLLOW` tail guards.
  - `prec_classify.go`, `prec_simple.go`, `prec_full.go`: operator-precedence
    tier classification, simple Prosa `expr` lowering, and hybrid stratified /
    contextual-`NOT` lowering.
  - `scc.go`: mutual binary-operator and bracketed/mixed JOIN SCC lowering.
  - `prec_reduce.go`: non-operator `%prec` reduction lowering.
  - `augment.go`: grammar-neutral `CategoryAugmentation` strict JSON parsing
    (`ParseCategoryAugmentation`), standalone Prosa identifier validation
    (`ValidateStandaloneCategoryAugmentation`), merging, and emission.
  - `bindings.go`: `GenerateTokenBindings` host-bindings JSON emitter.
  - `manifest.go`: deterministic `SelectManifest` parsing, validation, and
    pre-merge upstream inventory accounting.
  - `neutrality_test.go`: recursive AST guard (`TestCoreYaccimportNeutrality`)
    verifying whole-toolchain neutrality across `cmd/`, `fragments/`, `gogen/`,
    `yaccimport/`, and `pegimport/`.
  - `golden_lowering_test.go`: default-CI SHA-256 golden hashes across all
    core lowering strategies.

## Capabilities

- **Full Bison `.y` reader (`yaccimport/parse.go`):** parses C prologues (`%{ ... %}`),
  `%token`, `%left`, `%right`, `%nonassoc`, `%start`, `%type`, `%expect`, `%param`,
  quoted token aliases, character literals, dotted/hyphenated Bison identifiers,
  productions, `%prec` annotations, `%empty`, embedded C semantic actions, and
  mid-rule actions (normalized into deterministic synthetic helper rules).
- **Direct list/tail & nullable desugaring (`yaccimport/convert.go`,
  `yaccimport/analysis.go`, `yaccimport/list.go`, `yaccimport/list_guard.go`):**
  computes exact reachable closure from selected roots, converts pure direct
  left-recursive list rules (both unannotated and `%prec`-annotated) into EBNF
  repetition (or consuming right-recursive `p.Longest` tails under
  `-choice-policy longest` when overlapping `FOLLOW`, plus unified own-tail
  `L <tail>+` → `L__plus` and overlapping-suffix `L <tail>* <clause|suffix>` →
  `L__with_*` lowering with a uniform moved-choice continuation boundary guard
  over all complete moved alternatives, tails, and folded continuations),
  desugars nullable nonterminals and empty-only rules, and rejects any remaining
  unsupported zero-progress cycle with its exact rule chain. Every pure-list
  candidate is guarded on the
  **original parsed grammar** (prior to SCC and operator-precedence lowering) by
  both a unified trailing-continuation check across all base/recursive arms and
  an LR(1)-closure caller/`FOLLOW` check over competing caller and nested empty
  reductions, refusing lowering whenever Bison would reduce instead of shifting
  a tail token (refused pure lists are also withheld from operator-precedence
  lowering so the guard cannot be bypassed).
- **Hybrid operator-precedence lowering (`yaccimport/prec_classify.go`,
  `yaccimport/prec_simple.go`, `yaccimport/prec_full.go`):** mechanically
  lowers direct operator-precedence productions as separate grammars on pinned
  LeafKit `v0.1.1`:
  - Simple single-token operator grammars lower directly to Prosa `expr` (`p.Expr`).
  - Closed postfix arms with split shift-vs-reduction `%prec` are admitted and
    bound at their shift precedence level when the arm is not a strict prefix of
    another arm of `P` and its trailing symbol cannot continue internally on
    `P`'s shift tokens; prefix-conflicting or continuing-tail split postfix arms
    are refused.
  - Restricted expression grammars (without contextual-`NOT` entry) lower
    independently with a Prosa `expr` arithmetic/unary core, stratified `%left`
    tiers (supporting multi-token operator forms), `%nonassoc` comparisons, and
    nonassociative / postfix tiers.
  - Unrestricted expression grammars partition multi-tier operator subrules
    across their disjoint Bison shift-precedence tails, keep tightest unary/cast
    tiers as Prosa `expr` cores, and emit consuming right-recursive `p.Longest`
    pure and contextual-`NOT` sealed RHS tiers plus strictly-tighter re-entry
    cascades.
- **Mutual binary-operator SCC lowering (`yaccimport/scc.go`):** mechanically
  lowers the two mutual binary-operator SCC shapes:
  - Unbracketed stratified binary operators (e.g., `UNION`/`EXCEPT` < `INTERSECT`).
  - Bracketed, unbracketed, and mixed JOIN-style SCCs:
    - Left-reducing unbracketed arms narrow their RHS to `outer__atom` while
      bracketed arms keep recursive `outer`.
    - Mixed SCCs allow multiple bracketed arms to share an operator prefix when
      their trailing qualifier tokens are mutually disjoint, allow pure postfix
      arms, and lower strictly-lower-precedence right-shifting unbracketed arms
      via a two-level `outer__qual` / `outer` split that preserves Bison's exact
      **syntax-level CST nesting**. Post-parse C/C++ semantic-action tree
      rewrites are outside pure syntax conversion.
- **Non-operator `%prec` reduction lowering (`yaccimport/prec_reduce.go`):**
  detects bare `%prec` arms competing with an implicit identifier alias arm before
  a lower-precedence continuation terminal, synthesizes a continuation-excluded
  alias nonterminal for the implicit alias arm while keeping the full alias rule
  on explicit-keyword arms, and records any remaining unfactored non-operator
  `%prec` rules in `unfactoredNonOpPrec`.
- **Neutral category augmentations (`yaccimport/augment.go`, `-augment`,
  `-augment-sha256`):**
  `ParseCategoryAugmentation` strictly decodes a single `CategoryAugmentation`
  JSON object (`sourceName`, `inputSha256`, `ruleOrder`, `ruleTokens`),
  rejecting unknown fields, non-canonical schema key casing, repeated JSON
  object keys, trailing tokens, duplicate/orphan/empty rules, invalid Bison
  identifiers, negative line numbers, and augmentation tokens colliding with the
  augmentation's own category rules:
  - **Digest & provenance:** `-augment-sha256` verifies the raw `-augment` JSON
    file bytes (and standalone headers emit `// augment sha256: <rawSHA>`).
    An explicit `inputSha256` in JSON is preserved verbatim as upstream source
    provenance in both standalone reports (`inputSha256` alongside
    `augmentSha256`) and combined reports (`Report.Augmentations[i].InputSHA256`
    in both `summary` and `full` modes), defaulting to the raw JSON digest when
    omitted or empty.
  - **Standalone `-augment` mode (no `-in`):** requires valid unreserved Prosa
    identifiers (`ValidateStandaloneCategoryAugmentation`), emits rules in
    exact `ruleOrder` and tokens in first-occurrence deduplicated
    `ruleTokens[rule]` order, and supports `-report` / `-report-only` with
    `sourceName` (omitted when empty), `inputSha256`, `augmentSha256`,
    `totalEntries` (sum across categories), and `categories` (`map[string]int`).
  - **Combined `-in` + `-augment` mode:** accepts any valid Bison identifier
    (normalizing dotted, hyphenated, or Prosa-reserved names deterministically
    into `Report.SanitizedNames`), preserves existing `.y` rule order, appends
    newly synthesized rules in `ruleOrder`, keeps existing `.y` alternatives
    ahead of appended unique augmentation tokens, rejects active augmentation
    tokens colliding with retained grammar productions or other active category
    rules and active category rules colliding with upstream declared or built-in
    Bison terminals (`%token`, `%term`, `%left`/`%right`/`%nonassoc`,
    `%precedence`, `%prec`, and predefined `error`/`YYEOF`/`YYerror`/`YYUNDEF`),
    and enforces upstream `SelectManifest` exclusions before merging.
- **Direct host-bindings emission (`yaccimport/bindings.go`, `-bindings-out`):**
  `GenerateTokenBindings(externalTokens)` and `yacc2prosa -bindings-out FILE.json`
  emit deterministic Prosa host-bindings JSON (`operands` + `defaultRules`)
  directly consumable by `prosa generate-go -bindings` and `gogen.ReadBindings`,
  eliminating bespoke downstream JSON-scraping scripts. `-bindings-out` writes
  only on compilable success and is rejected with `-report-only` or standalone
  `-augment`.
- **Deterministic selection manifests & compact/full reports
  (`yaccimport/manifest.go`, `yaccimport/convert.go`, `-report-detail`):**
  `-select-manifest FILE.json` selects roots, target choice policy, `excludeRules`,
  and 0-based upstream `excludeAlts` validated strictly against the original `.y`
  grammar prior to augmentation merging and closure pruning:
  - `ConvertOptions.ReportDetail` accepts `"full"` (library default when empty)
    or `"summary"` (CLI `-report-detail` default).
  - Whenever a manifest is supplied, `Report.ManifestCounts` always emits
    `retainedProductions`, `excludedProductions`, `retainedAlternatives`, and
    `excludedAlternatives` (including explicit `0` exclusion counts).
  - `"summary"` omits the verbose `retainedRules`, `excludedRules`, and
    `excludedAlts` arrays while keeping all scalar diagnostics, `externalTokens`,
    `augmentations`, and `manifestCounts`. `"full"` includes the complete
    per-rule and per-alternative inventories with 1-based source line anchors.

## CLI usage

```sh
# Convert a Bison grammar with neutral category augmentation JSON, selection manifest,
# host bindings, and compact summary report
go run ./cmd/yacc2prosa \
  -in path/to/grammar.y \
  -verify-sha256 "$GRAMMAR_SHA256" \
  -augment path/to/categories.augment.json \
  -augment-sha256 "$AUGMENT_SHA256" \
  -select-manifest path/to/select_manifest.json \
  -out build/grammar.prosa \
  -bindings-out build/grammar.bindings.json \
  -report build/grammar_report.json

# Emit the full per-rule/per-alternative manifest inventory when auditing coverage
go run ./cmd/yacc2prosa \
  -in path/to/grammar.y \
  -augment path/to/categories.augment.json \
  -select-manifest path/to/select_manifest.json \
  -report-detail full \
  -report-only > build/grammar_report_full.json

# Emit standalone category rules from a neutral CategoryAugmentation JSON file
go run ./cmd/yacc2prosa -augment path/to/categories.augment.json -out build/categories.prosa

# Diagnostic report only
go run ./cmd/yacc2prosa -in path/to/grammar.y -roots start_rule -report-only
```
