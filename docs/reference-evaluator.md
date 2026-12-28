# Check recognition with the reference evaluator

Run the test-only evaluator from the repository root.

```bash
go test -count=1 -v ./internal/recognitionoracle
```

`make check` includes the reference evaluator. The tests load resolved Prosa
expressions through the frontend, scan target text with the Go standard library,
and interpret the resulting tokens directly. The differential harness builds
the generated Go parsers in a temporary module and exercises their public
`Parse` entry points.

## Subset

The evaluator takes one standalone root or selected node body. It scans
ASCII literals, positive ASCII sets and ranges, and lexical
sequences, alternatives, and groups. Lexical `?` and `{n}` are supported, as
is `+` on an ASCII class for named word tokens. Each token rule must consume
at least one byte when it succeeds. A standalone language root registers all
active named tokens. A selected node from a rootless fragment registers the
named tokens it references. In both modes, named tokens precede implied node
literals. The scanner picks the longest completed token at each byte offset,
breaking ties by registration order.

Node bodies can match literal token text or named token kinds. They support
sequences, groups, `?`, exact counts `{n}` from 0 through 64, two-arm choices,
and named captures of single token operands. The same exact-count limit applies
to lexical expressions. Along any nested lexical repetition path the product
of exact counts can be at most 1,000, the bound used by the regular expression
compiler. Capturing one field multiple times preserves the token
order. Full acceptance requires consuming the entire token stream.

The settings profile supports the default one-token First budget and local
Longest. First retries only when its first arm fails before accepting a token.
Longest picks the farthest successful local exit and favors the earlier arm on
ties. A suffix failure leaves the selected choice closed. See the
[recognition contract](specs/grammar.md#node-choice-and-commitment).

Skips, non-ASCII literals and classes, complement and folding, lexical pattern
references, node calls and recursion, unbounded node repetitions, lookahead
predicates, compound or node captures, recovery, host bindings and callbacks,
and choice or lookahead overrides outside the profile are unsupported. Grammar
preparation and settings decoding report unsupported forms before evaluation.

## Corpus and differential checks

The [eligibility manifest](../internal/recognitionoracle/testdata/eligibility.json)
covers every fixture in the [portable corpus](../gogen/testdata/recognition/corpus.json)
by its stable ID. Required choice fixtures must be included. For the
whitespace-free cases from `choices.prosa`, the harness checks that the corpus
tokens cover the complete input and removes the single unused space skip from
the oracle's copy of the grammar. Generated Go still runs the original corpus
grammar. Cases that require skips or Unicode classes have explicit exclusion
reasons.

The hand-authored controls cover both outcomes for the shared forms. They include
the un-factored and factored `color()` choice, a Longest choice that consumes
part of a required suffix, an equal-end tie, malformed input, and exact and
optional repetition. The bounded enumeration checks 1,386 inputs across six
grammar and policy settings. Each setting generates all strings from its fixture
alphabet up to four bytes, including empty input.

Acceptance compares the successful root byte span and the named captures with
their kinds, byte spans, and exact source slices. The root end must equal input
byte length for this subset. Rejection compares the outcome only. The
one-byte seeded disagreement in `TestReferenceResourceLimitsAndSeededDisagreement`
prints its grammar, input, effective settings, expected span, and observed span.

Oracle fuel and generated runtime limits measure different work. The first
control lowers oracle fuel while generated `Parse` succeeds with its defaults.
The second control applies a small LeafKit step limit to the generated grammar
while the oracle succeeds with adequate fuel. Either exhaustion makes a
comparison inconclusive. Rerun it with adequate budgets to establish parity.
