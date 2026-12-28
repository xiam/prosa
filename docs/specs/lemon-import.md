# Lemon importer extensions

The [Lemon import guide](../lemon-import.md) describes how to run the
importer and its other recognition boundaries.

## Scope of translation

Under the [native authoring policy](README.md#native-authoring-and-migration),
the importer handles Lemon LR table decisions such as shifts, reductions
and fallback. It strips C action blocks as described in the guide. The
emitted grammar must express the result using ordinary Prosa constructs.
It must never require authors to direct parser states or reductions.
Where the checks below cannot establish a safe translation, preserve the
specified diagnostic. Assisted migration does not permit silently dropping
a rule or treating a failed conversion as a partial success.

## Metadata and token classes

`%realloc` and `%free` each take one bare, braced or double-quoted identifier
without a trailing period. The parser records the directive and identifier
in `Report.Directives`. They do not add grammar symbols or change recognition.

`%token_class` accepts whitespace and single pipes between member tokens.
The list retains the written order regardless of separator. A pipe always
requires a terminal on its right. The existing precedence scan selects the
first member with declared precedence when computing a rule's implicit
precedence. `TestLemonAllocatorAndTokenClassSyntax` checks this order, the
metadata inventory and source locations for malformed directives.

## Nonterminal infix operators

A helper can consist of alternatives of one or two terminals, including
token classes and inline multiterminals. It must be used directly after the
left operand in a single expression rule. Each using alternative must have
explicit left- or right-associative reduction precedence. The first token of
each helper alternative supplies its shift precedence.

An expression may have both `expr op expr` and `expr op expr MARK expr` at
the same explicit reduction precedence. The marker is a single terminal
reserved for these suffix positions among the expression's operators.
Its Lemon action must shift at that position. The generated parser applies
the expression cutoff at the rule's reduction precedence to both operands
after the operator and tests the suffix marker after the first operand.
With the marker present the suffix operand is required.

`validateLRAliases` checks the original Lemon action tables. A second helper
token must remain distinguishable from the first operand, including at
shared prefixes and after fallback. Helper steps must keep their declared
shifts. When a source token is a valid operator lead and can fall back to an
atom, it retains the direct operator action in continuation states. The
operand state may use its fallback. An ordinary continuation operator may
use the same first token under the [shared lead conditions](#shared-operator-leads).
Direct acceptance by an enclosing caller's continuation causes a refusal.
`TestLemonNonterminalInfixOperators` checks the generated trees across
adjacent tiers, shared prefixes, suffixes, associativity and fallback.

### Independent marker uses

`validateLRAliases` checks mandatory and optional markers against each
selected root that reaches the expression. A separate rule can use the
marker directly or through a terminal class. At every original LR item
for that position the marker shift must advance that item, with
no competing expression shift or blocked expression reduction on that
lookahead. The reduction check follows the same lookahead through
possible prior reductions, including empty caller reductions after a shared
atom prefix. A separate use cannot start a caller continuation immediately
after the expression, including through nullable steps or enclosing callers.
The marker cannot participate in fallback in either direction.
`TestIndependentSuffixMarkers` and `TestRejectCompetingSuffixMarkers`
cover both choice policies and selected root orders.

### Fallback into a caller

`validateAliasCallers` follows nullable suffixes and enclosing callers.
If only a fallback target starts the continuation, `hasAliasPriority`
checks every helper lead at every expression goto in every selected
root that reaches the expression. All roots share the emitted expression. The lead must shift explicitly into a helper or reduce
an expression that shortens the stack. Such a reduction returns to
another checked goto with the same lookahead. Outside these continuation
states, a completed expression must retain its reduction on every
expected terminal lookahead. This excludes a caller that shares an atom prefix and shifts
the lead before the atom can reduce to an expression. The helper entry
checks still require the reduction to agree with precedence. A blocked
action, a caller reduction or a fallback shift cannot establish priority.

Once the lead shifts, the operand is required. At operand entry the same
token can fall back to an atom. The uniform fallback checks still apply
to every source in a chain. For example, a separate source that would
shift a caller's identifier in an expression continuation state can
still prevent conversion. `TestAliasCallerFallback` checks both choice
policies, nullable markers, fallback chains and conflicting roots.

### Mandatory suffixes

When only `expr op expr MARK expr` exists, the generated postfix tail
requires the marker and both operands. The first operand can include
another use of the helper. With a dedicated marker it parses as a full
expression. With a shared binary marker it admits continuations above
the marker's precedence. The final operand always uses the completed
rule's explicit reduction precedence and associativity.

A shared marker must be a singleton left-associative binary operator
`expr MARK expr` with matching shift and reduction levels below the
helper rule's reduction level. Every helper lead and postfix operator
must bind above it. No other continuation may share its level.
Weaker ordinary binary operators with matching shift and reduction
levels would shift the marker into their own right operand, so they
cannot finish the first operand at that marker. The importer rejects
other weaker continuations. The marker must shift in the original LR
state after the first operand. A shared binary marker cannot also serve
as an optional marker in the same expression.

For expressions with mandatory helpers, a nonassociative infix checks
for another operator of its tier immediately after its right operand.
A lower-precedence helper can therefore end that chain. A later operator
of the same tier can follow the completed helper when its reduction
precedence permits it. The importer rejects fallback aliases that would
escape this check.

`TestMandatoryInfixSuffix` checks the generated trees under both choice
policies. In `a JOIN b JOIN c SEP d SEP e` the inner operator groups
`b JOIN c SEP d`. In `a JOIN b SEP c SEP d` the last separator is binary
and joins the completed operator to `d`.

The importer rejects infix helper shifts or reductions that would require
context-dependent rewrites.

### Consuming postfix tails

For `expr ::= expr op tail. [PREC]`, `expandPostfixHelper` admits
helper alternatives of one or two terminal symbols. Each lead needs
declared shift precedence and the expression rule needs explicit
reduction precedence. The generated postfix uses the lead's shift
precedence. After the lead it consumes any second helper symbol and
the original tail. The original LR tables supply the proof that the
helper reduces to the enclosing rule and that the completed expression
retains its reduction on the lookaheads where Lemon expects it.

The importer checks every selected root that reaches the expression.
Lemon must shift the helper lead, possibly after precedence reductions,
and any second helper symbol must take its original shift. Caller
shifts shared with the helper, fallback into the helper, and helper
occurrences outside the postfix operator position are rejected. An
ordinary operator can share the first helper token under the
[shared lead conditions](#shared-operator-leads). Tail terminal membership
and child rules come from their original positions after the helper.

`formatConsumingPostfixTail` factors shared prefixes and requires
disjoint next tokens at each remaining choice. For a group using only one
postfix helper, a shorter complete payload cannot compete with a longer
payload along the same prefix. A nullable child requires an immediately
following terminal. Its consuming branch
must start on different tokens, and its empty branch requires matching
that terminal as lookahead. Both branches then consume the terminal.
This allows an empty payload inside a delimiter pair and still rejects
an incomplete pair.

A consuming helper tail can end a nonassociative chain when its lead
binds below the nonassociative operator. The local right-operand guard
still rejects a second operator of the same tier when the first
operator's right operand includes a tighter helper.

`TestLemonPostfixHelperTails` checks generated trees under both choice
policies, including shared helper prefixes, missing tail tokens, and
operators whose shift and reduction precedences differ.

### Shared operator leads

`lowerOneLemonExpr` groups ordinary infix and postfix forms and operator
helpers by their first terminal. The group uses one shift precedence.
Each infix branch keeps its original reduction level and associativity
when choosing the cutoff for its final operand. An end guard on a prefix
or a split infix reproduces an explicit Lemon nonassociative error. A
pending reduction can finish the expression before that lookahead is
checked, leaving the next operator available to the enclosing expression.
Incompatible original end actions cause a refusal. An independent
nonassociative infix retains its native binary kind and right operand
when its native same-tier rejection agrees with Lemon and no continuation
emitted as a postfix can bypass or prolong that rejection. This check uses
the continuation's shift level and final operand cutoff, including for
unshared leads. Mandatory suffix markers retain their first-operand
cutoff and optional markers still require an operand once shifted.

For every selected root that reaches the expression,
`validateSharedExprLead` checks that the lead belongs to operator items
through the original same-lookahead reductions. It rejects a shift that
would also advance a caller and checks the shifts and reductions of
ordinary tails. A proved ordinary reduction can be used by priority
checks for other operator leads in the same expression. Forms in the
same group can also share a helper's second terminal if their original
items advance along the same prefix. The original helper checks still
validate the helper shifts, helper reductions, and marker shifts. Groups containing a helper
reject fallback from the shared lead or effective fallback into it.
Ordinary groups retain uniform fallback into their lead. Source-located
errors identify the conflicting action or occurrence when the proof
fails.

`factorOperatorTails` parses an identical prefix once and checks
that the next-token sets of the remaining branches are disjoint. This
includes the first tokens of a right operand and any delimited payload.
At a shorter ordinary postfix ending, a shift into a longer ordinary form
or the second token of a helper takes priority where the original action
advances that extension. Negative lookahead on the shorter branch
excludes the extension's start tokens. An incomplete extension therefore
fails under both choice policies. Identical complete branches and competing actions without a
proven representation are refused.

`TestSharedOperatorLeads` checks full input, token spans and tree grouping
under both choice policies. Its combined grammar exercises short and
extended comparisons, both kinds of helpers on a shared lead, nullable
delimited payloads, independent marker uses, and adjacent precedence
levels in both selected-root orders.

## Contextual fallback at entry

`lrModel.actionAt` reports the winning action and the terminal that supplied
its explicit table entry. A pending reduction runs before lookup. Otherwise
the first explicit hit wins along the fallback chain, including a reduction
or error. The default applies when the entire chain misses.

`bindContextualEntry` admits a shared expression atom or list item when one
source token falls back to a single original leading terminal step. That
terminal must keep its own shift at every entry. The source must either take
that same step through fallback or shift directly in a state whose calls
can all carry a negative lookahead. The source cannot also be a declared
entry token for the same rule. A selected standalone root or internal Pratt operand
cannot carry a caller guard. The importer rejects unproved entries with the
original rule's source location and the winning action.

For a list, the base must be a single item. The only recursive arm must
repeat that item after one consuming terminal separator, and the item must
have one alternative beginning with a terminal step. The entry guard goes
on the call to the list. The same item rule can serve every occurrence,
including consuming recursive calls. The other item steps and reduction
guards still have to satisfy ordinary lowering checks. The separator can
follow a completed item within the list, and a separator reachable through
the list's external callers still counts as an overlap. Under longest
choice, `checkContextualListBoundary` admits a shared separator only
when the caller immediately requires a terminal whose effective shift
is disjoint from the first item step after the separator. An unproved
boundary produces a source error.

`TestContextualFallbackEntries` checks both choice policies, both selected
root orders, nullable and enclosing callers, multi-hop fallback, explicit
errors, and recursive items. It checks complete consumption and the roles
and spans of accepted nodes. `TestContextualFallbackRefusesUnprovedEntry`
and `TestContextualFallbackKeepsCallerSeparatorOverlap` exercise unsupported
entry splits and genuine caller overlap.
`TestContextualFallbackRefusesCallerItemAfterSeparator` covers a caller
that requires a complete item after the shared separator.

## Precedence inside list items

`repeatedItemSeparator` recognizes a list candidate among expression arms
when every recursive arm has the form `items SEP item`. The same singleton
terminal `SEP` must lack declared precedence throughout. Each `item` matches
a base alternative by symbol name and ordered terminal members. Explicit
rule precedence overrides, prefix arms and infix arms exclude this path.

The original LR model retains the item's contribution to rule precedence.
`checkItemBoundary` rejects a separator in the first tokens of a caller's
suffix or, for a nullable suffix, in the caller's follow set. The usual
list checks for shifts, reductions and fallback still apply.
`TestLemonItemPrecedence` covers recognition, operator precedence and
caller boundaries.

## Delimited lists

`checkDelimitedList` admits a directly left-recursive list with one nested
tail `items OPEN items CLOSE` and any number of disjoint single-terminal
tails. `OPEN` and `CLOSE` are distinct singleton terminals. Base alternatives
are empty or single terminals, with starting tokens disjoint from the tails
and the closer. Every production calling the list must immediately follow it
with the same closer. The caller owns that token. A continuation that can
start with a repeated tail requires a source diagnostic.

`classifyPureListGuarded` checks original LR shifts and reductions before
lowering the list to repetition. For an empty base, entry before a tail may
first reduce to the empty list. The importer checks that the same lookahead
shifts the tail before admitting this entry. The resulting recognizer can
take an empty nested group only when the list has an empty base.
`TestLemonDelimitedListRecursion` checks consuming and nullable bases,
valid nested groups, missing and extra closing tokens, and overlapping
caller continuations.


## Fallback in list continuations

`terminalFallbackList` admits ordinary lists with single-terminal bases
and single-terminal recursive tails. It also admits the delimited shape
above, including its empty base and consuming nested tail. A terminal step
can use a class or inline terminal alternatives.

`checkListFallbackActions` uses the winning action and terminal hit of the
original LR tables. Every declared member must still shift the original
symbol. A fallback source joins the emitted members only when it shifts that
symbol at every state and selected root reaching the step. A winning explicit
caller shift can therefore exclude a fallback source from the recursive tail
while the base still accepts it. The guard checks completed list reductions
on their original lookaheads and on fallback lookaheads that can reach a
shift. This includes an empty delimited base that must reduce before its first
item on the same lookahead.

The effective tail starts must be disjoint. For a delimited list, the closer
and nonempty base starts must also remain separate from the tail starts.
`checkListTailOwnership` refuses a repeated shift that would also advance a
caller or displace an expected caller reduction. Once proved, the repeated
tail starts do not contribute to the list's external FOLLOW set.
`TestLemonListFallbackContinuations` checks nested groups, item order, empty
input, full consumption and caller token ownership under both choice policies.
`TestLemonListFallbackRefusesUnprovedContinuation` checks a blocked empty
reduction, a shared shift and disagreement across selected roots.

## Nullable recursive prefixes

`proveNullablePrefixLists` recognizes `prefix ::= .` and
`prefix ::= items SEP.` when each `items` arm starts with `prefix` and
then consumes an item. `SEP` is a single terminal. The reachable grammar
uses the prefix only in those leading positions, and the prefix cannot be
a selected root. Acyclic item helpers can be nullable when the whole item
consumes. A nonnullable helper with a nonrecursive base arm may also use
`item ::= OPEN item CLOSE.` with two distinct single terminals. Each
self-call then follows a shift and requires the closer on return. Other
cycles in the item helpers produce a source diagnostic. After a common
sequence of symbols, competing item alternatives must have disjoint
starting tokens or satisfy the shared-shift proof below. An item cannot
start with the separator.

The importer proves the shape against the original LR model for every
selected root that reaches the list. Item lookahead must select the
empty-prefix reduction at entry and the recursive-prefix reduction after
the separator. Both reductions take the same prefix goto from the list
entry state. Caller entry guards recognize the proved empty reduction
through a chain of first-symbol calls, including a consuming recursive
caller. An entry that requires an unproved chain of reductions produces
a source diagnostic. Each original separator and item shift must accept
exactly its declared terminals, and each required item reduction must win.

When an item has a recursive helper, the entry proof checks for an original
shift through each item arm on its starting tokens after the prefix goto.
`checkPrefixRecursiveCall` checks each LR state after the opener. On the
helper's starting tokens, the original actions must reach the first shift
without a non-consuming cycle. For each child arm, the original path from
the call state must end in that arm's reduction on the closer and use the
goto from the call state to advance the caller past the child. The usual
item shift check then applies to the closer. These checks use the finite
set of original states and rule positions, independent of nesting depth.
When a conversion admits recursive items, `blockedFirstAtCall` checks
candidate negative guards against an exact shift trace from the original
state and item position. A token that reaches a child shift through
same-lookahead reductions remains available to that child. The check
applies across selected roots and to sibling alternatives of shared
helpers, including consuming recursive callers and reused acyclic rules.
Acyclic nullable children with a blocked start keep their context-specific
lowering. If a remaining guarded lookahead first reduces at a nullable
cyclic child's call, the importer reports a source diagnostic because
the guard could suppress an empty return.
A caller continuation cannot take the list separator, including through a
nullable suffix or a fallback target. A blocked action or unsupported
interaction produces a source diagnostic.

A short item arm can end with a lead helper while a long arm starts with
a different lead helper, a single discriminator terminal, and at least
one required operand. Each lead helper must consist of one-terminal
alternatives that each accept a distinct set of terminals. For each shared
start, the two helper alternatives must shift the same original LR symbol.
The proof applies to the first item position, after the original nullable
prefix for a list arm, or at the beginning of an item helper.

`prefixItemChoice.prove` checks every original entry position in every
selected root that reaches the choice, including a root that calls the
item helper independently of the list. On the discriminator, Lemon must
reduce the long lead, take its goto, then shift the discriminator. The
next step must still shift through a required operand. The discriminator
cannot take part in fallback or belong to a continuation of the short arm.
On each lookahead that belongs to the short arm's caller, Lemon must
reduce the short lead and the short arm. `prefixItemReturns` follows their
original item positions and gotos through intervening reductions to a
caller shift or EOF acceptance. A default reduction on its own does not
establish a return. The proof uses a finite walk of original states and
rule positions, including when callers are recursive.

The importer emits negative lookahead for the discriminator at the end
of the short arm. The long arm keeps the mandatory discriminator and
operand, and both arms keep their lead helper nodes. This prevents an
incomplete long arm from returning as a short item under either choice
policy. Unproved shared starts, including a direct terminal competing
with a reducing lead or a lead that needs more than one shift, produce a
source diagnostic. `TestNullablePrefixSharedItem` covers recognition,
consumption, node roles, spans, nesting and both rule and root orders.
`TestNullablePrefixSharedItemRefusals` covers competing callers, conflicts,
fallback and nullable operands.

After the proof, `materializeNullablePrefixList` lowers the parent to
one item followed by zero or more separator-and-item pairs. Items are
resolved against their original rule indices and positions. Helpers must
lower consistently across the contexts in which the list uses them.
A missing item, leading separator, doubled separator or trailing
separator fails. The lowered list and its item children retain their source
spans and input order. `TestNullableRecursivePrefix` and
`TestNullableRecursivePrefixRefusals` cover both choice policies and reversed
root orders. `TestNullablePrefixRecursiveItem` checks recursive nesting,
spans and caller terminator ownership. `TestNullablePrefixRecursiveItemRefusals`
checks nullable or unproductive recursion and competing actions.

## List entry reductions

`lowerNonExprFromLALR` checks the original entry states for each selected
root. On a declared list FIRST token, an entry reduction must reach a shift
through an original base or, after an empty base, through an original tail.
`traceListEntryRule` follows the winning action on the same lookahead. It
checks each item position, requires the exact completed rule for each
non-consuming reduction and takes the goto from the state that entered
that rule. Recursive rule re-entry before a shift, a competing reduction
and an explicit error cannot establish this proof.
A proof checks each reachable state and item position once for its
lookahead. A cached success is usable only when none of its required
rules is already active in the enclosing path. If the proof fails,
the diagnostic reports the winning action reached after the most
same-lookahead reductions.

At an ordinary list base or tail, a leading item's entry guard excludes a
token only when that item lacks a proved shift through its own reductions.
When an enclosing production starts through such a list, the same proof
can enter that production by shifting an item or by reducing the list
and shifting the caller's token.
An ordinary list admitted by the entry proof needs consuming tails, distinct
starts across its base alternatives, tail alternatives and their ordinary
helper rules, and disjoint caller lookaheads. If it can reduce empty, its
consuming bases must start on different tokens from its tails. The list's own
tail FIRST set does not enter its external FOLLOW set. The original reduction
checks still cover caller lookaheads and EOF, including a caller's required
terminator after zero items. Empty-only helper roots still cannot be emitted.

An enclosing production's alternative that reaches such a list needs a
distinct start from competing alternatives. This check includes indirect
callers and starts reachable after nullable prefixes. A nullable caller must
also leave its continuation's overlapping tokens to that continuation.

`TestLemonListEntryReductions` checks empty input, terminator ownership in
an ordinary and a recursive caller, repeated items and a nullable item
prefix under both choice policies.
`TestLemonListEntryRefusesUnprovedPath` checks a competing reduction, a
repeated token shared with a caller and overlapping tails and helpers in
both orders, including overlaps in direct, recursive and nullable indirect
callers.
`TestLemonListEntrySharesHelperProofs` checks bounded traversal of shared
helpers and the competing reduction diagnostic.
