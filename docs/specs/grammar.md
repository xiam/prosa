# Prosa grammar

This document specifies how to write a definition in the Prosa DSL.
The `fragments` package and CLI (`prosa check`, `prosa link`, and
`prosa generate-go`) read this syntax through the [frontend](frontend.md).
The [Go generator](go-generation.md) implements standalone grammars (including
`skip` trivia, `expr` operator-precedence declarations, consuming node/expr/root
recursion, and configurable `first`/`longest` choice policy) and consuming
recursive rootless host fragments (including opt-in `defaultRules` and `expr`
operator pattern bindings).

## Worked definition

This language accepts a nonempty list of assignments. The same file defines
the token kinds, the tree structure and the parser entry point.

```prosa
language Assignments
version 1.2.3

class D = 0-9
class Letter = a-z | A-Z
pattern Word = Letter (Letter | D)*
token Identifier = Word
token Equal = "="
token Number = D+

node Assignment = Identifier->name Equal (Number | Identifier)->value

root File = {
    Assignment->items
    ("," Assignment->items)*
}
```

For `x=12,y=x`, the lexer emits `Identifier Equal Number $literal0
Identifier Equal Identifier`. Here `$literal0` carries the comma text. The parser returns a `File` with two `Assignment` children
in its `items` field. Their names are identifier leaves `x` and `y`.
The first value is a number leaf `12`, and the second is an identifier leaf
`x`. The comma and equals signs have no field. The definition rejects
`x=` (missing value), `x=12,` (missing assignment) and `x=12!!`
(no token for the first exclamation mark). It also rejects `x = 12` because
this particular language declares no space token. The definition was checked
against the EBNF. The tree and these four rejections were checked by hand
using the token and node rules.

## Declaration syntax

A declaration introduces a name or sets a property of the definition. In
`pattern Word = Letter+`, the declaration introduces `Word` and its expression
`Letter+` specifies what to match.

Read each production as a set of forms the definition can take. In this
EBNF dialect, quoted strings are exact terminals, slash-delimited expressions
are lexical regular expressions, and uppercase names denote terminals.
Juxtaposition is sequence. Parentheses group terms, a vertical bar separates
alternatives, and postfix `?`, `*` and `+` mean optional, zero or more,
and one or more. The template `body{x}` substitutes production `x` at each
use. The two ignore rules apply between terminals. To check the productions, apply the layout rules below and parse the result
with Lark's Earley parser.

Use UTF-8 source text. A physical line break is LF, CRLF or CR. Outside a
quoted string, `//` starts a comment that ends immediately before the next
line break or at EOF. Recognize strings and remove comments on physical lines
before joining the lines of a braced body. The literal `"//"` matches two slashes.
One logical line holds one declaration. After `=`, an opening brace on the
same line starts a body. Inside it, treat physical line breaks between terms
as spaces, including the break that ends a comment. Count braces in exact
repetitions when locating the matching closing brace. Quoted strings,
comments, and Unicode class atoms (`\p{Name}`) contribute no braces to this
count. The closing brace ends the body.
Blank lines and a final line without a line break are valid.

```ebnf
start: NL* (declaration (NL+ declaration)* NL*)?
declaration: /language(?![A-Za-z0-9_])/ NAME | /version(?![A-Za-z0-9_])/ VERSION
           | /import(?![A-Za-z0-9_])/ STRING ( /as(?![A-Za-z0-9_])/ NAME )?
           | /class(?![A-Za-z0-9_])/ NAME "=" body{class_expr}
           | /pattern(?![A-Za-z0-9_])/ NAME "=" body{lex_expr}
           | /token(?![A-Za-z0-9_])/ NAME "=" body{lex_expr}
           | /skip(?![A-Za-z0-9_])/ NAME "=" body{lex_expr}
           | /expr(?![A-Za-z0-9_])/ NAME "=" body{expr_body}
           | /(?:node|root)(?![A-Za-z0-9_])/ NAME "=" body{node_expr}
reference: NAME ("." NAME)?
body{x}: x | "{" x "}"

class_expr: member ("|" member)*
member: "^" member | "@" reference | "(" class_expr ")" | "[" class_expr "]" | folded_class
      | UNICODE_CLASS | character ("-" character)?
character: BARE | STRING
folded_class: (FOLD | ASCII_FOLD) (STRING | "[" class_expr "]")

lex_expr: lex_seq ("|" lex_seq)*
lex_seq: lex_term+
lex_term: lex_atom count?
lex_atom: STRING | reference | "[" class_expr "]" | folded_class | "(" lex_expr ")"
count: "?" | "*" | "+" | "{" UINT "}"

node_expr: node_seq ("|" node_seq)*
node_seq: node_term+
node_term: lookahead_term | node_atom (count | "->" NAME)?
lookahead_term: ("&" | "!") lookahead_atom
lookahead_atom: reference | STRING | "(" lookahead_atom ("|" lookahead_atom)* ")"
node_atom: reference | STRING | "(" node_expr ")"

expr_body: "atom" node_expr (";" expr_op)* ";"?
expr_op: "prefix" UINT op_match ("as" NAME)?
       | "infix" ("left" | "right" | "nonassoc") UINT op_match ("as" NAME)?
       | "postfix" UINT op_match ("as" NAME)? ("tail" node_expr)?
op_match: reference | STRING

NAME: /(?!i(?=["\[]))(?!(?:language|version|import|as|class|pattern|token|skip|node|expr|root)(?![A-Za-z0-9_]))[A-Za-z_][A-Za-z0-9_]*/
BARE: /[A-Za-z0-9]/
FOLD: /i(?=["\[])/
ASCII_FOLD: /ascii:(?=["\[])/
UINT: /[0-9]+/
VERSION: /[0-9]+\.[0-9]+\.[0-9]+/
STRING: /"(?:[^"\\\r\n]|\\["\\nrt]|\\x[0-9A-Fa-f]{2}|\\u[0-9A-Fa-f]{4})*"/
UNICODE_CLASS: /\\p\{[A-Za-z_][A-Za-z0-9_]*\}/
NL: /\r\n|\r|\n/
%ignore /[ \t]+/
%ignore /\/\/[^\r\n]*/
```

Names are case-sensitive ASCII identifiers. The declaration keywords and `as`
are reserved as whole words, including after a capture arrow. For example,
`Version->revision` is valid and `Version->version` is invalid. Read the longest identifier or integer at its
position. Double quotes delimit strings. The escapes `\n`, `\r`, `\t`,
`\"`, `\\`, `\xHH` (two ASCII hex digits, decoding to scalar `U+0000`–`U+00FF`),
and `\uHHHH` (four ASCII hex digits, rejecting UTF-16 surrogates `U+D800`–`U+DFFF`)
are supported. Literal Unicode scalar values may appear directly between quotes.

## Files and namespaces

The entry has one language, an optional version and one root. A fragment is a
file of imports, classes, patterns, tokens, skips, nodes, `anyof` declarations, and `expr` declarations. An empty or comment-only fragment exports no declarations. Each file has its own
namespace. Entry and imported source paths must resolve to regular files. Import paths resolve relative to the importing file. A path ending
in `.prosa` selects that exact file. For `import "../integer"`, exactly one of
`../integer.prosa` and `../integer/root.prosa` must exist as a regular file.
Report both candidates when both or neither match. Absolute paths and paths
containing a colon are invalid.

The final path component, minus any `.prosa` suffix, supplies the namespace.
Use `as num` to override it, including when the basename is a reserved word.
Namespace names must be valid identifiers and unique among aliases and
declarations in their file. A qualified reference such as `num.Integer`
addresses a declaration in the imported file. In class expressions use
`@num.Digit`. An imported file's own aliases are private. Forward references
are valid. Validate declaration structure and reference scope and kinds even
in unused fragments. Reject import cycles. Multiple paths resolving to the
same canonical filename identify one module.

The root and every token and skip declared in the entry are active. Follow references
from these declarations to activate their dependencies. An unused imported
token or skip contributes no matcher, and an unused node contributes no literal.
Visit the entry first, then visit imports depth-first in written order, visiting
each canonical file once. Within each file use declaration order. This defines
the precedence of active named tokens and skips with equal match length.

## Resolution and matching

| Declaration | Meaning |
| --- | --- |
| `language Name` | Names this language definition. Required in the entry file. |
| `version 1.2.3` | Gives this definition an optional revision of three unsigned decimal components. At most one is allowed. |
| `class Name = …` | Defines a set of Unicode scalar values. Membership consumes one symbol. |
| `pattern Name = …` | Names a reusable lexical expression. |
| `token Name = …` | Compiles a lexical expression into a named token matcher. Each match emits one leaf of this kind. |
| `skip Name = …` | Compiles a lexical expression into a named trivia matcher. Each match is consumed by the lexer and omitted from the significant token stream while preserving UTF-8 byte spans on remaining tokens. Cannot be referenced from other declarations. |
| `node Name = …` | Matches token leaves and child nodes. Each success constructs a node of this kind. |
| `expr Name = …` | Declares an operator-precedence expression rule (`atom` plus semicolon-separated `prefix`, `infix left\|right\|nonassoc`, and `postfix` operators with optional `as Kind` and `postfix` `tail` node expression). |
| `root Name = …` | Declares a node and designates it as the parser entry point. The entry file declares exactly one root. Parsing starts there and returns the declared node after it consumes the entire token stream. |

Declarations may refer forward. Put class, pattern, token, skip, node and expr names
in one namespace and reject duplicates. A root declaration introduces its name in the same namespace as any other node.
Its body and captures follow the same rules, and other nodes may refer to it by name.
Field names belong to their enclosing
node. The language name and revision are metadata.

**Classes.** A bare ASCII letter or digit denotes itself. Quote punctuation,
spaces and other symbols. A quoted class operand must decode to one scalar.
Use `@Name` for a class reference. The inclusive range `a-z` takes two exact
one-symbol endpoints in ascending code point order. Prefix `^` complements the
following member, including an entire range. Union `|` has the lowest
precedence. Complement excludes EOF because there is no symbol at EOF.
The prefix `i` must touch the opening quote or bracket. Apply Unicode simple
case folding by including all single-scalar equivalents of each member. Thus
`i[a-z]` folds the range, while `i"a"-"z"` has an invalid range endpoint.
The prefix `ascii:` must likewise touch the opening quote or bracket (leaving
bare identifiers such as `a` or `ascii` followed by `"..."` or `[...]`
unchanged as adjacent terms). `ascii:` applies ASCII-only case folding: for
each member, ASCII letters `'a'-'z'` and `'A'-'Z'` fold strictly between their
ASCII lower- and uppercase counterparts, while ASCII non-letters and all
non-ASCII scalars (including Unicode simple-fold equivalents such as `U+212A`
and `U+017F`, or accented letters such as `"é"`) match only themselves. In
`ascii:[...]` and `ascii:"x"`, folding applies to the evaluated operand after
resolving any inner `@Name`, `^`, or union; an outer complement (`^ascii:[a-z]`)
complements the folded set, whereas an inner complement (`ascii:[^a]`) folds
the complemented set. `ascii:"a"-"z"` has an invalid range endpoint, and
`ascii:"ab"` or `ascii:""` in a class expression is invalid because a folded
class literal must decode to one scalar.
`\p{Name}` denotes a standard Unicode General Category or binary property class
(case-sensitive). Supported General Categories are `C`, `Cc`, `Cf`, `Co`,
`Cs`, `L`, `Ll`, `Lm`, `Lo`, `Lt`, `Lu`, `M`, `Mc`, `Me`, `Mn`, `N`,
`Nd`, `Nl`, `No`, `P`, `Pc`, `Pd`, `Pe`, `Pf`, `Pi`, `Po`, `Ps`, `S`, `Sc`,
`Sk`, `Sm`, `So`, `Z`, `Zl`, `Zp`, and `Zs`. Supported binary properties are
`ASCII_Hex_Digit`, `Bidi_Control`, `Dash`, `Deprecated`, `Diacritic`,
`Extender`, `Hex_Digit`, `Hyphen`, `IDS_Binary_Operator`,
`IDS_Trinary_Operator`, `Ideographic`, `Join_Control`,
`Logical_Order_Exception`, `Noncharacter_Code_Point`, `Other_Alphabetic`,
`Other_Default_Ignorable_Code_Point`, `Other_Grapheme_Extend`,
`Other_ID_Continue`, `Other_ID_Start`, `Other_Lowercase`, `Other_Math`,
`Other_Uppercase`, `Pattern_Syntax`, `Pattern_White_Space`,
`Prepended_Concatenation_Mark`, `Quotation_Mark`, `Radical`,
`Regional_Indicator`, `STerm`, `Sentence_Terminal`, `Soft_Dotted`,
`Terminal_Punctuation`, `Unified_Ideograph`, `Variation_Selector`, and
`White_Space` (corresponding to the Go 1.23+ baseline subset of Go's
`unicode.Categories` and `unicode.Properties`; membership follows the active
Go toolchain's `unicode.Version` data). Unicode class atoms compose with `|`,
`^`, `@Name`, `(...)`, `[...]`, and `i[...]`, and cannot serve as range
endpoints (`a-\p{L}` and `\p{L}-z` are invalid).

**Patterns, tokens and skips.** A bare name refers to a class or another pattern.
A string matches its decoded contents in order. A Unicode-folded string
(`i"..."`) in a lexical expression matches each scalar using Unicode simple
folding. An ASCII-folded string (`ascii:"..."`) matches each scalar in order
using ASCII-only case folding (`'a'-'z'` ↔ `'A'-'Z'`, with all other ASCII and
non-ASCII scalars matched literally). An inline class consumes
one symbol. Postfix counts bind first, then sequence, then choice. Parentheses
override precedence. `P{0}` matches the empty sequence. Each match starts at
a fixed input position. In the pinned Go backend a lexical expression
contributes every reachable end position at which it can finish. A sequence
feeds each end of a term into the next term. Choice combines the ends of its alternatives. Optional also admits
the starting position. Repetition feeds each iteration's ends into the next
one, subject to the count. An empty iteration contributes no new end, so it
cannot make an unbounded repetition loop. For example, `D+ "0"`
matches `120` by ending the repetition after `12`. The longer `D+` match
on `120` cannot complete the sequence. Spaces between terms in the definition consume no
target input. See ByteScan v0.7.0's `core.Sequence`, `core.Choice` and
repetition combinators, and Prosa's `TestLexicalPrecedenceAndEnds`.

**Standalone tokenization.** Before lowering parser expressions, walk the
source expressions of selected declarations and their dependencies. Register
one exact matcher per distinct decoded parser literal, including literals in
predicates, `expr` operators and operands of `{0}`. Reject empty node literals
and token or skip declarations that can match empty input.

Standalone Go `Tokens` and `Parse` require at least one registered matcher.
For example, this grammar passes `prosa check` and `prosa generate-go` but
provides no named matcher or parser literal.

```prosa
language Probe

root Entry = Entry{0}
```

Even on empty input, scanning fails before the root can match the empty
sequence. See [failure categories](#failure-categories).

At each input position commit the longest nonempty completed match. On an
equal end position, a named matcher (`token` or `skip`) wins over an inline
literal. Among named matchers, the earliest declaration in the active
[file and declaration order](#files-and-namespaces) wins. A named winner
emits its flattened public token kind unless it is a `skip`. An inline
winner in generated Go has the exact matched text and a generated
`$literalN` kind, where `N` is the zero-based encounter index of that
distinct literal during this walk. Match inline operands by text. The
generated kind can change when the emitted literal order changes.

A winning `skip` advances the input like any other match and emits no
significant token. A shorter skip cannot hide a longer token. A skip and a
token with the same end use the written order without any skip preference.
A grammar can also declare whitespace as an ordinary `token` and consume
it in parser rules. The scanner does not consult the parser before committing
a token. See [Go generation](go-generation.md#standalone-parsers-and-matchers)
and `TestSkipTriviaTieBreakingAndErrors`.

Generated `Tokens` and `Parse` require valid UTF-8 target input. Matching
uses Unicode scalar values with the class and folding rules above. It
applies no Unicode normalization. The span of an emitted token is
`[start, end)` in bytes of the original input, with the supplied source ID.
The slice at that span equals the token's original text, even across skipped
multibyte input. Reduction spans follow LeafKit and may start in leading
trivia. The defining-file spans in the [frontend](frontend.md#reader)
refer to the grammar source instead.

A [lexical-only Go package](go-generation.md#inputs-ownership-and-selection)
exports matcher constructors. The host chooses which matchers to register,
in which order, and how to handle trivia and input validation. The
constructors keep their ByteScan lexical expression semantics. A
[host-bound parser package](go-generation.md#typed-host-bindings)
likewise leaves the scanner and input handling to its host.

**Nodes and expressions.** A bare name in a node or `anyof` expression refers to a token kind, another `node`, an `anyof` declaration, an `expr` declaration, or the root. In an `expr` declaration, bare names refer to a token kind, a `node`, an `expr` declaration, or the root (`anyof` references are rejected in `expr`), and `atom`, `prefix`, `infix`, `postfix`, `left`, `right`, `nonassoc`, and `tail` are contextual clause words rather than globally reserved keywords; `anyof` and `expr` are reserved. Operator matchers (`op_match`) accept a non-empty quoted literal or a `token` reference. Higher integer precedence binds tighter. Grouping,
counts, sequence and choice have the same precedence as in lexical expressions.
Only a named node constructs a tree node. Prefix `&` (positive lookahead) and
`!` (negative lookahead) test the next significant token without consuming it;
their operand must be a `token` reference, a non-empty quoted literal, or a
parenthesized alternation of tokens and non-empty quoted literals, and lookahead
terms cannot take quantifiers or captures. A quoted operand matches one
token whose entire text equals the decoded literal. The leaf keeps the kind
selected by the lexer, including when captured with an arrow. For example, given
`token Identifier = Word`, the node operand `"if"` matches an identifier
leaf whose entire text is `if`. On the single token `iffy`, it fails. A
token-name operand tests the kind. At end of input `&` fails and `!` succeeds
for these token and literal operands. Both leave the input position and the
tree unchanged.

Parser sequences run on significant tokens in order, continuing each term
from the position reached by the preceding term. In the default Go lowering,
`?` takes one successful operand or none if the attempt fails without
consuming. `*` keeps successful consuming iterations until one fails without
consuming. `+` requires an initial success and then behaves like `*`. A
failed attempt that leaves the input position advanced propagates failure.
A later term's failure does not give back a successful optional match or
repetition iteration. For example, `Word* Word` rejects a stream consisting only of
`Word` tokens. `{n}` is a sequence of exactly `n` copies; `{0}` consumes
nothing in the parser. Its operand can still affect tokenization. For example,
with no competing named matchers, `root Entry = "ab"{0} "a" "b"` scans `ab` as a single
`$literal0` token with text `ab`. The parser expects `a` first and rejects
that token. Removing `"ab"{0}` leaves two tokens, `a` and `b`, and the same
input parses successfully. See `gogen.Generate`, `gogen.generator.node` and
LeafKit v0.1.1's `Session.wrapper`
and `Session.repeat` for the lowering and execution.

Standalone parsing requires the root to succeed and exhaust the significant
token stream. Trailing input can be covered by skips. Extra significant
tokens cause a syntax failure even if the root matches a prefix.

### Node choice and commitment

Each choice tries its alternatives from the same significant-token position.
The effect of `|` in a node, root or expression body depends on the effective
[Go choice configuration](go-generation.md#choice-configuration) of the rule
that declares it. A referenced rule uses its own configuration. The table
describes ordinary choices with recovery disabled and one reading per operand.

| Policy | Local decision | What reaches the enclosing sequence |
| --- | --- | --- |
| `first` (default) | Try arms in written order. Commit as soon as an arm succeeds, including empty success, or its accepted prefix reaches the token budget. An arm that fails below the budget gives the next arm a fresh attempt at the choice entry. | The first committed success, or failure if a committed arm fails. |
| `longest` | Compare successful local exits by farthest input byte. Equal endpoints favor the earlier written arm, then the earliest derivation within that arm. Failed trials cannot win. | Only the winning exit, or failure at the choice if no arm succeeds. |

The default budget is one accepted token. An explicit `first` budget counts
tokens the arm actually accepts. Testing a predicate, offering a mismatching
token, reading EOF and skipping trivia spend none of it. Nested choices count
toward the enclosing budget only through the prefix that survives. A choice
that rolls back restores the original position and discards that trial's
captures and child results. Earlier captures in the surrounding sequence
survive a rollback confined to the nested choice.

A local winner can still fail at the next term or leave extra tokens at the
end of the parse. Failure of that continuation never reopens the completed
choice. An enclosing choice may still try an arm from its own entry if its
policy allows it. Ordinary `node`, `expr`, and `root` choices emit one reading
in standalone parsing; `all` is rejected as a whole-grammar `-choice-policy`
generation option.

### Ambiguous declarations (`anyof`)

An `anyof` declaration keeps every top-level alternative that fits the complete
input:

```prosa
anyof Name = alternative | alternative | ...
```

- `anyof` is a reserved declaration keyword (alongside `node`, `expr`, and
  `root`). It declares a node of kind `Name` (with host bindings, the
  binding's `slot` and `kind`), and captures work as in `node`.
- A reading survives when it and the rest of the grammar consume the complete
  input and no enclosing `longest` choice discards it (which is refused at
  check/generation time).
- One surviving reading produces an ordinary `Name` node.
- Two or more surviving readings covering the same span produce one node of
  kind `leafkit:ambiguity` in place of the `Name` node. Its `Children` are the
  surviving `Name` nodes in alternative order, then LeafKit's split-position
  and derivation order within one alternative. Its `Fields` map is empty.
- When surviving readings end at different positions, LeafKit reports the
  ambiguity higher in the tree, up to the whole input. `Parse` and
  `ParseWithDiagnostics` return that `leafkit:ambiguity` node directly with
  the grammar-root readings as children (without the synthetic `$file`
  wrapper) and the span of those readings.
- No surviving reading is an ordinary syntax failure.
- A choice nested inside an `anyof` alternative keeps the declaration's
  effective choice policy (`first` or `longest`): the grammar option, or with
  host bindings the declaration's binding. Top-level alternatives of an `anyof` rule are
  never reported as shadowed by `prosa check`, while nested choices inside an
  `anyof` alternative are still analysed.
- Readings can share child nodes, forming a read-only graph rather than a
  strict tree; callers must not mutate returned nodes in place.
- Existing recursion and list checks apply unchanged (left-recursive `anyof`
  rules stay rejected).
- Host generation (`-bindings`) accepts `anyof` when the declaration's rule
  binding, explicit or from `defaultRules`, gives `slot` and `kind`. A
  transparent binding is refused at the declaration. The host supplies the
  ambiguity builder and handles whole-input ambiguity roots
  ([host contract](go-generation.md#ambiguous-declarations-anyof)).
- **Refused cases:** `prosa check` and `prosa generate-go` refuse `anyof`
  (1) when reachable from any alternative of a choice with effective policy
  `longest` (from `-choice-policy`, `defaultRules.choicePolicy`, or a rule's
  `choicePolicy`), (2) when referenced by an `expr` atom or operator, and
  (3) as the effective entry rule (`root`, `-entry-rule`, or `-select`). These
  refusals apply with and without `-bindings`. At parse time,
  `ParseWithDiagnostics` refuses recovery (`parser.ErrGrammar`) when
  `RecoverySite.Production` is an `anyof` rule or a production reachable from
  one.

When a caller enables
[scoped recovery](go-generation.md#structured-diagnostics-and-scoped-recovery)
or a host supplies a recovering operand, LeafKit applies its recovery rules.
In particular, `longest` prefers a clean exit to a repaired exit before
comparing byte endpoints (LeafKit v0.1.1 `chart.longest`).

These rules follow the pinned LeafKit choice contract
(`TestNestedFirstCommitment`, `TestLongestKeepsOneReadingAndBreaksTiesByArm`).
`TestChoiceTraces` runs the following cases against generated Prosa parsers.
The [example grammar](../../examples/choices/choices.prosa) includes both choices.

```prosa
node Statement = Name->assigned "=" Name->value | Name->callee "(" ")"
node Suffix = (Name->short | Name->long "(") "(" ")"
```

For `color()`, the scanner offers `Name("color")[0,5)`, `"("[5,6)`,
`")"[6,7)`, then EOF at byte 7.

| Effective policy | `Statement` on `color()` | `Suffix` on `color()` |
| --- | --- | --- |
| Default `first` | The first arm commits at byte 5. It expects `=` at the opening parenthesis and fails. | The short arm succeeds at byte 5. The suffix takes both parentheses and completes at EOF. The `short` field is `color`. |
| `first`, budget 2 | The first arm fails after one token, so its `assigned` capture is discarded. The call arm consumes both parentheses and completes at EOF. Only `callee` is present. | The short arm succeeds with one token and commits immediately. The suffix completes at EOF with `short`. |
| `longest` | The call arm is the only successful local exit. It completes at EOF with `callee`. | The long arm wins at byte 6. The suffix expects `(` at the closing parenthesis and fails. |

A LeafKit grammar using `All` for `Suffix` would also pass the short exit
at byte 5 to the suffix, which is the only complete reading here.
`Statement` also accepts `color=green` under either choice policy. The
call arm in `Statement` can succeed locally on `color() color`, but the
extra name prevents complete success.

### Captures and field presence

The arrow gives the token or child node immediately to its left a field name.
An uncaptured term still participates in recognition. A captured choice such
as `(Number | Identifier)->value` preserves the selected kind. Use
`(A->items)*` to capture each repetition. Reject a capture whose operand can
yield zero or multiple direct children. The core permits one suffix per term.

Field shape is determined from structural paths through the declaration,
including written alternatives that can be shadowed by the effective choice
policy. A field with exactly one value on each path is required. A field
that can be absent and holds at most one value is optional. A field that can
receive multiple values is a list. For `Tie = Name->first | Name->second`,
both fields have optional shape. The first arm wins whenever both match.
At runtime, a successful rule contributes only the captures from its retained
reading. Repeated occurrences of a field append in source order.
An absent optional field or empty list contributes zero values. For
`Fields` in the example grammar, `longest` on `red,blue green=lime` leaves
`items` as `red`, `blue`, `green` in that order and leaves `note` absent.
The failed assignment trial at `red,` contributes no second copy of `red`.
Empty input leaves both fields empty. See
[Go field representation](go-generation.md#standalone-parsers-and-matchers).

### Directly recursive lists

Standalone Go generation admits a directly recursive `node` or `root` with
two arms. The first arm starts with an uncaptured self-reference, then takes one
uncaptured nonempty literal separator and one item. The second arm takes the same
item. An item is a nonempty literal, a named token, or a node reference proven to
consume at least one token. Both items may use the same field name to collect
their values, as in this list of names.

```prosa
token Name = [a-z]+

node List = List "," Name->items | Name->items
```

This declaration recognizes the same list as
`Name->items ("," Name->items)*` under both `first` and `longest`. A selected
`List` parses `a` as one `List` node spanning `[0,1)` with one item spanning
`[0,1)`. It parses `a,b` as one `List` node spanning `[0,3)` with `a` then
`b` in `items`, at `[0,1)` and `[2,3)`. A captured node item keeps its
own tree and span. Without arrows, ordinary uncaptured token and child
handling applies. Separators add no field. A list tail that takes its
separator requires another item. An item node can consume the same spelling
under its own recognition rules. For example, an item defined as `Name ","?`
can consume the comma in `a,` as part of a single item.

The selected entry must prove that the list's separator cannot also start a
caller's continuation. For example, `Entry = List ";"` can use the list.
`Entry = List "," Name` is rejected at the `List` reference. Its input `a,b`
could otherwise have a reading with `a` in the list and `b` in the caller,
which greedy repetition would consume inside the list. The same check applies
through nested calls and nullable suffixes. See the
[Go generation proof](go-generation.md#directly-recursive-list-lowering).

### Worked recognition traces

The runnable [Recognition grammar](../../examples/recognition/recognition.prosa)
uses a tag, a word, a decimal serial ending in zero, and optional punctuation.

| Input | Selected significant tokens with half-open byte spans | Result |
| --- | --- | --- |
| `"  猫 café  120。  "` | `Tag[2,5)`, `Blank[5,6)`, `Word[6,11)`, `Serial[13,16)`, `$literal1[16,19)` | Accepts. Captures `café` and `120`. |
| `"猫 東京  230"` | `Tag[0,3)`, `Blank[3,4)`, `Word[4,10)`, `Serial[12,15)` | Accepts at EOF without punctuation. Captures `東京` and `230`. |

On `猫`, the named `Tag` wins the tie with `Word` and the inline literal.
Both `&"猫"` and `"猫"` match that token by text. A single space is
`Blank` because it precedes the tied `Layout` matcher. Two spaces go to
`Layout` by length. The final zero of the serial is matched by the last
term of `[0-9]+ "0"`. On `猫舌 café  120` the longer `Word` wins at
the start and `&"猫"` fails. On `猫 café  終` the negative predicate
fails on `Word`. On `猫 café  120  終` the root matches a prefix and
full-consumption checking rejects the extra token. A combining accent
(U+0301) after `cafe` has no lexical match in this grammar. The
precomposed `é` belongs to `\p{L}`.

### Failure categories

| Category | Current Go behavior |
| --- | --- |
| Scanner configuration | With no registered matchers, scanning valid UTF-8 (including empty input) fails at runtime. Both `Tokens` and `Parse` return an error matching `bytescan.ErrNoRules` via `errors.Is`. |
| Target input rejected | `Tokens` rejects malformed UTF-8 or reports the byte offset of a character with no match. If scanning succeeds, `Parse` rejects when the selected root fails or leaves a significant token unread. |
| Resource exhaustion | Generated `Parse` uses finite LeafKit defaults and propagates `parser.ErrLimit` through `errors.Is`. Scanning completes before those parser limits apply. A limit failure leaves the recognition outcome undetermined. |
| Unsupported grammar or generation limit | A valid frontend expression can exceed a backend's supported constructs or bounds. Go rejects lexical recursion, potentially non-consuming node repetition, exact counts above 1,000 and oversized ByteScan matcher compositions before rendering. Malformed grammar source is diagnosed separately by the frontend. |

### Future backend compatibility

The behavior above describes the current Go output with ByteScan v0.7.0 and
LeafKit v0.1.1. It leaves other backend choices open. For example,
shorter or contextual token selection, regex-style backtracking at the parser
level and normalization can change acceptance or the source slices consumers
observe. A future backend proposing one of those choices needs to declare
the difference and check inputs with overlapping tokens, partial failures and
multibyte spans before claiming compatibility. Class and simple-fold
membership depend on the active Go Unicode tables. Treat generated inline
kind numbers and human-readable diagnostics as backend details.

## Design rationale

**When is a name useful for a token?** A generator can collect punctuation
such as the inline comma in the worked definition before it builds the lexer.
Several nodes can use the same spelling and share one matcher. A name is
useful when the kind of leaf matters to the tree consumer. For example,
declaring `token If = "if"` before `token Identifier = Word` gives `if` its
own kind. An inline `"if"` lets a particular node recognize that spelling
while other nodes can still accept it as an identifier.

An inline matcher participates in longest-match selection across the grammar.
For example, adding `"=="` to one node lets the lexer emit a single leaf on
`==` wherever it occurs. A node expecting two consecutive `Equal` tokens
would then need to account for that spelling.

**Why allow anonymous groups?** In the worked definition,
`(Number | Identifier)->value` chooses between leaves the lexer already
emitted. The group introduces no lexical priority decision. Capturing the
choice gives both alternatives the same field while preserving each leaf's
kind. Parentheses also let a quantifier apply to a sequence such as
`("," Assignment->items)*` without adding a wrapper to the tree.

**Why distinguish a class reference from a literal?** In `class Hex = @D | D`,
`@D` includes the members of the named class and the bare `D` includes the
letter itself. The prefix allows single-letter class names and keeps the
meaning of a bare character independent of other declarations.

**Why use counts and an explicit root?** A count such as `D{7}` records the
input requirement directly and leaves the generator free to choose how to
track repetitions. Writing `root File = …` marks the entry point where the author defines its body.
A reader can find the entry point even when several nodes would make
plausible roots, and the language author can choose a descriptive node name.

### Recommendations for grammar authors

- When a keyword should win a tie with an identifier, declare the keyword
  token first. Check both the keyword (`if`) and a longer word that starts
  with it (`iffy`).
- Keep a choice inline when its alternatives fill the same role, as in
  `(Number | Identifier)->value`. Introduce a named node when consumers of
  the tree need to distinguish that construct as a child in its own right.
- Capture the values that tree consumers need. In a comma-separated list,
  leaving `","` uncaptured keeps the field focused on the list items.
  Capture the separator too when its position matters to those consumers.

## Scope and open areas

The core grammar above covers class literals, ranges, Unicode general-category
and property classes, references, union, complement, and folded operands;
lexical choice, sequence, grouping, counts,
and expression bodies; node expressions, captures, field shapes, named token
terminals, and inline quoted token operands; `skip` trivia declarations;
`expr` operator-precedence declarations; single-token lookahead predicates;
root node declarations; line comments; and file/import namespaces.

Set intersection and subtraction (including prefix slash), parameterized
patterns, named reusable token-level expressions, retained trivia channels, and captures
with both repetition and an arrow on the same term remain open. This core also
leaves recursive lexical definitions and non-consuming recursion or repetition
unresolved. The worked
definition has none of these cases.

## Describing Prosa in Prosa

The declaration syntax is itself a language. For example, given token kinds
for a keyword, an identifier and an equals sign, and a node for a pattern
body, this fragment describes a pattern declaration in Prosa.

```prosa
token PatternKeyword = "pattern"
token Equals = "="
token HorizontalSpace = [" " | "\t"]+

node PatternDecl = {
    PatternKeyword HorizontalSpace Identifier->name
    HorizontalSpace? Equals HorizontalSpace? PatternBody->body
}
```

This fragment consumes spaces and tabs explicitly. A complete self-description
must also recognize comments and line breaks. A future bootstrap check can generate
a parser from that definition, parse the definition again, and compare the
resulting trees.
Reference resolution and root cardinality are validation rules applied to
the parsed declarations.
