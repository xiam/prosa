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

## When to author a rule directly

If a conversion stops at a list separator, check whether the next token
starts another item or belongs to the enclosing rule. Write that distinction
in a [native grammar](specs/README.md#native-authoring-and-migration)
and test an empty list, a complete list and a dangling separator. Compare
the resulting tree and spans with the intended syntax. Reuse independently
converted fragments where they fit. Keep the handwritten lexer or token
mapping in the consumer. See the [translation limits](specs/lemon-import.md#scope-of-translation).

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
  - inline multiterminals (`A|B`) and named classes such as
    `%token_class choice A | B C.` share an LR shift when their ordered member
    lists match. Use spaces, pipes, or both between class members.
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
  - The same keyword can enter an expression atom or the first item of a
    separated list through fallback in one caller and shift directly in
    another. In the second caller, the direct path must succeed on its own.
    If it fails later, the parser rejects the input. The importer also checks
    where a list ends when its caller can use the same separator. See the
    [contextual entry conditions](specs/lemon-import.md#contextual-fallback-at-entry).
- **Nullable productions:** The importer preserves lookahead guards from the
  full empty derivation when it omits a nullable symbol. Each derivation
  applies its entry, child, and reduction guards at the same lookahead.
  An empty choice is blocked only when every empty alternative blocks it.
- **Precedence inside list items:** With `%left EQ.`, the rules
  `items ::= NAME EQ VALUE.` and `items ::= items COMMA NAME EQ VALUE.`
  can still describe a list. Leave the separator unranked. Each recursive
  tail must repeat a base item after the separator, and the caller must
  leave that separator to the list. See the
  [list safety checks](specs/lemon-import.md#precedence-inside-list-items).
- **Delimited lists:** A rule such as `items ::= items OPEN items CLOSE.`
  can repeat nested groups when its caller continues with `CLOSE`. The
  importer supports both empty and single-terminal bases within this
  [delimited list subset](specs/lemon-import.md#delimited-lists).
- **List entry through empty reductions:** A list with an empty base such
  as `items ::= .` and `items ::= items ITEM.` can consume zero or more
  items. With `input ::= items END.`, the list stops before the required
  `END`. An item may also have a nullable prefix when Lemon reaches the
  intended item on the same lookahead. Repeated alternatives and their
  ordinary helpers need distinct starting tokens. A recursive caller
  can still own the token that follows an empty list. A caller alternative
  that reaches the list needs a distinct start from competing alternatives.
  [List entry checks](specs/lemon-import.md#list-entry-reductions).
- **Fallback in repeated lists:** With `%fallback ID OTHER.`, a list
  using `names ::= ID.` and `names ::= names ID.` can accept `OTHER`
  wherever Lemon shifts it as `ID`. If the caller is
  `input ::= names OTHER.`, the explicit caller shift ends the list.
  For `OTHER OTHER`, the first token belongs to `names` and the
  second belongs to `input`. Delimited lists can also accept fallback
  items inside nested groups. See the
  [list continuation checks](specs/lemon-import.md#fallback-in-list-continuations).
- **Nonterminal infix operators:** An operator helper such as
  `op ::= JOIN.` or `op ::= JOIN DETAIL.` can appear in
  `expr ::= expr op expr. [JOIN]`. A rule such as
  `expr ::= expr op expr SEP expr. [JOIN]` requires both operands after
  `op` when there is no short form. The first operand can contain another
  such operator. The final operand ends according to `[JOIN]`. A
  lower-precedence binary `SEP` can also join completed expressions.
  Adding the short form makes the suffix optional and requires a dedicated
  expression marker. A separate rule can still consume that marker directly
  or through a token class when its use is independent in all selected roots.
  A completed mandatory helper can separate two otherwise
  nonassociative operations. See the [operator conditions](specs/lemon-import.md#nonterminal-infix-operators).
- **Operator or alias:** With `%fallback ID JOIN.` and an optional
  identifier after an expression, `JOIN` can still start an infix helper.
  The importer checks operator priority across all helper leads and
  selected roots, even if only one caller needs fallback.
  Then `ID JOIN JOIN` uses the last token as the right operand, and
  `ID JOIN` fails because that operand is missing. A caller that accepts
  the operator token directly, including after a shared atom prefix,
  remains outside the
  [supported subset](specs/lemon-import.md#fallback-into-a-caller).
- **Recognized metadata directives (recorded in `Report.Directives`):**
  `%token`, `%token_type`, `%default_type`, `%type`, `%destructor`,
  `%default_destructor`, `%token_destructor`, `%extra_argument`, `%extra_context`,
  `%name`, `%token_prefix`, `%include`, `%code`, `%syntax_error`, `%parse_accept`,
  `%parse_failure`, `%stack_overflow`, `%stack_size`, `%realloc`, `%free`.
  Use an undotted bare, braced or quoted identifier for an allocator name,
  for example `%realloc grow_stack`.

### Nullable recursive prefixes

For a separated list, each item can begin with a shared prefix that is
either empty or the list followed by its separator.

```lemon
input ::= entries.
prefix ::= .
prefix ::= entries COMMA.
entries ::= prefix NAME.
entries ::= prefix STAR.
```

The same list shape works with either choice policy. Each separator requires
another item. The emitted list keeps the item order and spans, and the
prefix produces no node. A consuming recursive caller can wrap the list
when its entry reaches the list through first symbols. The importer checks
separator ownership and item entry for each selected root.

An item can also wrap itself in two distinct single terminals. For example,
replace `entries ::= prefix NAME.` with the following rules.

```lemon
entries ::= prefix item.
item ::= NAME.
item ::= OPEN item CLOSE.
```

The importer checks that the opener shifts before recursion and the child
returns before the closer. A base arm can use an empty helper before its
first token when Lemon reduces the helper and then shifts that token.
Another rule can call the same item when Lemon also reaches the item shift
from that caller. When callers share a rule, guard checks also preserve
valid starts of its other alternatives. The wrapped items retain their
nested nodes.

Two item alternatives can also start with the same token through different
one-token helpers when Lemon uses the next token to choose the reduction.
For example, these additional rules distinguish an unqualified name from
a name with a suffix.

```lemon
item ::= plain.
item ::= lead DOT NAME.
plain ::= LABEL.
lead ::= LABEL.
```

After `LABEL`, `DOT` commits to the second alternative and requires
`NAME`. The short arm retains its `plain` node and the long arm retains
its `lead` node. Callers may end an ordinary item at their own return
tokens, including the list separator and the recursive closer. A caller
that competes for `DOT` or an unproved shared start produces a source
diagnostic. See the [nullable prefix conditions](specs/lemon-import.md#nullable-recursive-prefixes).

### Consuming postfix tails

The importer can lower a one- or two-token helper such as
`op ::= CHECK.` and `op ::= NEG CHECK.` in
`expr ::= expr op OPEN args CLOSE. [CHECK]`. The lead token sets the
shift precedence. The bracket annotation sets the Lemon rule's reduction
precedence. If `args` declares an empty alternative, `OPEN CLOSE` is
allowed and the closing token is still required.

A delimited payload and a name can follow the same helper when the next
token distinguishes the alternatives after a shared prefix. Once the
input selects a tail, missing delimiter or name tokens fail. The
[postfix operator conditions](specs/lemon-import.md#consuming-postfix-tails)
describe the LR checks and collision limits.

### Shared operator leads

Several operator forms can start with one token. For example, an ordinary
postfix `expr NEG NIL` can share `NEG` with an infix helper `NEG MATCH`
and a postfix helper `NEG INDEX`. A binary `expr CMP expr` can also share
`CMP` with `expr CMP TAG LINK expr` when `TAG` cannot start the ordinary
right operand.

The lead sets shift precedence. Each infix form keeps its own reduction
precedence for parsing its final operand. Nonassociative prefixes and
infixes follow Lemon's original actions at their ends, including around
postfix forms with a separate lead. The generated parser consumes a
common prefix once, including a shared second helper token when the
remaining continuations are distinct. Once the next token selects an
extension, the parser requires it to finish. This prevents a shorter
form or a separate operator from consuming that input. Ambiguous
continuations and tokens claimed by other rules can cause a source-located
refusal. See the
[shared operator lead conditions](specs/lemon-import.md#shared-operator-leads).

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
  nullable expression atoms and unproven empty branches in postfix tails.
  An omitted empty branch can change the accepted input even if it has
  no guard.

Caller continuations that can consume a delimited list tail remain outside
the supported subset. Downstream compatibility requires replay with the
consumer's pinned preprocessed grammar and bindings.
