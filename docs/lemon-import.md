# Import Lemon grammars (`lemonimport` / `cmd/lemon2prosa`)

`lemonimport` and the `lemon2prosa` CLI mechanically convert a clearly
bounded, strictly language-neutral subset of standard Lemon (`.y`) grammar
definitions into rootless Prosa fragments (`.prosa`), ready-to-use host token
bindings JSON (`-bindings-out`), and deterministic JSON conversion reports
(`-report-out`).

Both `lemonimport/` and `cmd/lemon2prosa/` are strictly language- and
grammar-neutral (enforced by `yaccimport/neutrality_test.go`): target-language
lexers, keyword tables, action semantics, and downstream grammar bundles belong
exclusively in consumer repositories.

## Quick usage

```sh
lemon2prosa \
  -in grammar.y \
  -D FEATURE_A \
  -out grammar_gen.prosa \
  -bindings-out grammar.bindings.json \
  -report-out report.json \
  -report-detail full
```

## Supported `.y` syntax and semantics

- **Entry selection (`-roots` / `%start_symbol`):** Entry nonterminals are
  selected in strict priority order:
  1. explicit `-roots` flag (`ConvertOptions.Roots`),
  2. selection manifest `roots` (if `-select-manifest` is given),
  3. standard undotted `%start_symbol NAME` or `%start_symbol {NAME}` (dotted
     `%start_symbol NAME.` is rejected),
  4. first production's LHS nonterminal.
- **Productions & preprocessing:**
  - `lhs ::= rhs.` and empty/epsilon rules `lhs ::= .`
  - inline multiterminals (`A|B`) and `%token_class CLASS TOK1 TOK2 ... .` share
    an LR shift when their ordered member lists match
  - symbol aliases `sym(alias)` and trailing C action blocks `{ ... }` stripped
    cleanly and counted in `Report.StrippedAliases` / `Report.StrippedActions`
  - conditional compilation `%ifdef NAME`, `%ifndef NAME`, `%else`, `%endif`
    controlled by repeatable `-D NAME` flags (all symbols undefined by default).
    Directives start at column one. The importer blanks their full lines and
    excluded lines before scanning comments or action blocks, preserving source
    line and column numbers.
- **Precedence (`%left`, `%right`, `%nonassoc`, `[TOKEN]`):**
  - Follows Lemon's `FindRulePrecedences` rule: explicit `[TOKEN]` after `.`
    overrides rule precedence; otherwise uses the leftmost RHS terminal (scanning
    `%token_class` and `A|B` members in declaration order) with declared
    precedence. A rule can place its precedence annotation before or after its
    C action block.
  - Preserves per-terminal shift precedence and rule reduction precedence across
    both standard Prosa `expr` rules and split shift-vs-reduce rules (such as
    `%token_class` operators mixing multiple precedence tiers or multi-token
    infix tails via `postfix ... tail ...`).
  - Outside `expr`, preserves precedence-resolved shift/reduce and reduce/reduce
    decisions via LALR(1)-guided single-token negative lookaheads (`!tok`) and
    context specialization when acyclic. The conflict pass compares reductions
    in grammar source order, followed by synthetic alternatives from augmentation.
- **Context-sensitive `%fallback TARGET SRC1 SRC2 ... .`:**
  - Models Lemon's action lookup (`explicitTable` hit including `%nonassoc`
    explicit errors blocks fallback; `explicitTable` miss checks `%fallback`
    chain before `defaultReduce`), rewriting admitted terminal steps and
    blocking overridden reductions with `!tok`. The importer checks for shifts
    that become available on the same lookahead after a chain of reductions.
    Lemon's compressed shift-reduce states reduce before the next action
    lookup. When a nonassociative shift becomes an error, the competing
    reduction still participates in default selection. Conversion reports a
    source error if the same lookahead must retain both an explicit error
    and a non-default reduction, or if a list or expression loses a guard.
- **Nullable productions:** The importer preserves lookahead guards from the
  full empty derivation when it omits a nullable symbol. Each derivation
  applies its entry, child, and reduction guards at the same lookahead.
  An empty choice is blocked only when every empty alternative blocks it.
- **Recognized metadata directives (recorded in `Report.Directives`):**
  `%token`, `%token_type`, `%default_type`, `%type`, `%destructor`,
  `%default_destructor`, `%token_destructor`, `%extra_argument`, `%extra_context`,
  `%name`, `%token_prefix`, `%include`, `%code`, `%syntax_error`, `%parse_accept`,
  `%parse_failure`, `%stack_overflow`, `%stack_size`.

## Fail-closed diagnostic boundaries (`file:line:col`)

`lemonimport` fails closed with source-located errors (`file:line:col`) and
emits no parser output on:

- `%wildcard` and any unsupported syntax-affecting Lemon directive,
- active productions referencing Lemon's built-in `error` recovery symbol,
- any unresolved Lemon action conflict (`SSCONFLICT` from overlapping
  `%token_class` / multiterminals / terminals, unresolved S/R, or unresolved
  R/R),
- malformed or unclosed `%ifdef` / `%ifndef` / `%else` / `%endif` conditionals,
- duplicate precedence annotations or C action blocks on one production,
- an empty grammar after selection and augmentation,
- fallback, conflict, `$eof` lookahead, or recursive interactions outside what
  Prosa `expr` and LALR-guided PEG lowering can faithfully preserve, including
  nullable expression atoms and postfix-tail children. These positions refer
  to consuming nodes, so even an unguarded empty alternative would change
  the accepted input if omitted.
