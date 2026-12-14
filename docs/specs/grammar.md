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

For `x=12,y=x`, the lexer emits `Identifier Equal Number "," Identifier
Equal Identifier`. The parser returns a `File` with two `Assignment` children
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
file of imports, classes, patterns, tokens, skips, nodes and expr declarations. An empty or comment-only fragment exports no declarations. Each file has its own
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
a fixed input position. Preserve every possible end needed by later terms.
For example, `D+ "0"` can match `120` by ending the repetition after `12`.
Spaces between terms in the definition consume no target input.

Before scanning target input, collect the decoded string literals from active
node expressions. Compile one exact token matcher per distinct literal
alongside the named token matchers. Reject an empty node literal.

At each input position choose the longest nonempty token match. On a tie,
a named matcher (`token` or `skip`) wins over an inline literal. Among named matchers, the
earliest declaration wins. If only the inline matcher wins, the token's
kind is identified by its decoded literal text. Report a
lexical error when no token matches. Reject a token or skip definition that can match
empty input. Non-skipped tokens are emitted to the parser in order; matched `skip`
trivia is omitted from the significant token stream while preserving byte offsets.
A target language may either declare `skip` trivia or declare whitespace as an
explicit `token` and consume it in node rules.

**Nodes and expressions.** A bare name in a node expression refers to a token kind, another node, an `expr` declaration, or the root. In an `expr` declaration, `atom`, `prefix`, `infix`, `postfix`, `left`, `right`, `nonassoc`, and `tail` are contextual clause words rather than globally reserved keywords; only `expr` is reserved. Operator matchers (`op_match`) accept a non-empty quoted literal or a `token` reference. Higher integer precedence binds tighter. Grouping,
counts, sequence and choice have the same precedence as in lexical expressions.
Only a named node constructs a tree node. Prefix `&` (positive lookahead) and
`!` (negative lookahead) test the next significant token without consuming it;
their operand must be a `token` reference, a non-empty quoted literal, or a
parenthesized alternation of tokens and non-empty quoted literals, and lookahead
terms cannot take quantifiers or captures. A quoted operand matches one
token whose entire text equals the decoded literal. The leaf keeps the kind
selected by the lexer, including when captured with an arrow. For example,
given `token Identifier = Word`, the node operand `"if"` can match an
identifier leaf with text `if`. It cannot match the prefix of `iffy`.

The arrow gives the token or child node immediately to its left a field name.
An uncaptured term still participates in recognition. A captured choice such
as `(Number | Identifier)->value` preserves the selected kind. Use
`(A->items)*` to capture each repetition. Reject a capture whose operand can
yield zero or multiple direct children. The core permits one suffix per term.
When the same field receives values more than once, append them in source
order. Across possible matches, a field with exactly one value is required,
a field with at most one is optional, and a field that can receive multiple
values is a list.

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
