# Choice shadowing analysis

`prosa check` calls `gogen.Check`, which runs the same validation as
`gogen.Generate` and analyzes choices in the resulting emission closure. The
CLI writes warnings to stderr and preserves a successful exit status.
Generation continues to use the configured grammar and choice semantics.
See the [CLI guide](../usage.md#validate-grammars) for an invocation and
[the grammar contract](grammar.md#node-choice-and-commitment) for commitment.

## Proof and witness

For a choice in an emitted node or root, the analysis uses that declaration's
effective policy and lookahead budget after options and bindings are applied.
It examines choices under bounded `first`, where a zero configuration value
means an effective budget of one accepted token. The analysis requires every
arm of that choice to be a fixed, nonempty sequence of named token references
or inline literals. Sequences can include grouping and captures.

A warning requires two arms with identical token tests throughout the budget.
Every reading that matches the later arm therefore also reaches the commitment
point of the earlier arm if that earlier arm is tried. The checker constructs a
witness for the later arm and checks the preceding arms in source order. On
the witness, the first arm to commit must be the arm with the matching prefix,
and its remaining tests must fail. The witness describes input from the
choice entry, which can be inside a larger rule.

For standalone generation, the checker samples the named-token matchers
and joins sample lexemes with either no separator or a single space. It scans
the candidate using the active ByteScan rules in the same order as the
generated scanner. The candidate must actually produce only the significant
tokens required by the later arm. Under host bindings the witness describes
a token sequence at the choice entry. Host-provided lexing determines its
source spelling.

The warning names both arms by their one-based source order and prints
defining-file paths with one-based line and rune column. When two uncaptured
arms can be factored to let the witness distinguish their suffixes, it prints
that rewrite. Choices with captures or more than two arms receive general
factoring guidance. See `TestCheckShadowedImportedAlternatives` and
`TestCheckShadowingRespectsScannerAndFactorsFullPrefix`.

## Coverage

A shared prefix alone is insufficient. The analysis skips `longest`, unbounded
lookahead, and lexical-only configurations. With enough bounded lookahead for
the witness to fail before the earlier arm commits, the checker is silent. It
also leaves choices with a successful earlier arm outside the analysis
because they lack the required rejecting witness.

Rules with host guards and choices whose arms contain opaque host operands,
overridden literals, predicates, parser-rule calls, nested choices or
repetition are outside the proof. Choices within expression declarations
are also outside the analysis. An independently supported nested choice in a
node or root can still receive a local warning. An exact repetition of zero
omits its operand from analysis because the parser never executes it. The
checker uses bounded token sequences and bounded lexical sampling, so a witness
requiring other lexemes or separators can be missed. See
`TestCheckShadowingInsideExactRepetition`, `TestCheckShadowingControls` and
`TestPortableRecognitionCorpus`.
