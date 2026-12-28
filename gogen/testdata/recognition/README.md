# Portable recognition corpus

`corpus.json` contains hand-authored expectations for Prosa recognition and
named tree captures. The multilingual assignment inputs and byte coordinates
come from ByteScan's published fixtures. Choice expectations follow
the [Prosa recognition contract][choices].

## Schema version 1

The corpus records the Unicode data version and an array of suites. Each suite
names a grammar file relative to this directory and gives its effective
settings. `entry` is the selected node. `choicePolicy` is `first` or `longest`.
`lookahead` is the accepted-token budget for `first`, or `null` for `longest`.

Each case has a stable `id`, UTF-8 `input`, and an `outcome` of `accept` or
`reject`. The `diagnosticStage` is `none` on acceptance, `lex` on scanner
rejection, or `parse` when the scanner succeeds and the parser rejects.
Cases with successful scanning list all significant `tokens` in source order,
with skipped input and EOF omitted. Acceptance also includes the selected
`tree`.

Spans in `bytes` are zero-based, half-open UTF-8 byte pairs. Every token and
node records its `kind` and exact source slice as `text`. A node adds a
`fields` object, which can be empty. Each key is a present capture name, and
its array gives the captured tokens or nodes in source order. Omit absent
fields. Field keys have no order. Compare text against the original UTF-8
bytes, preserving composed and decomposed spellings.

Run `go test ./gogen -run '^TestPortableRecognitionCorpus$'` from the
repository root. The Go reader generates each suite's parser in a temporary
module and checks the declared Unicode version, results, spans, and source
slices. A negative control shortens one expected span and verifies that the
comparison reports the fixture ID and span mismatch.

[choices]: ../../../docs/specs/grammar.md#node-choice-and-commitment
