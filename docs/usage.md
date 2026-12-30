# Use Prosa

Prosa ships three strictly language-neutral CLIs backed by the ByteScan/LeafKit
frontend (`fragments`), the Go generator (`gogen`), and the Bison/Yacc and PEG
importers (`yaccimport`, `pegimport`):

- `prosa check -in FILE [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only]`
  validates a grammar (and optional host bindings) through both the frontend and
  the Go generator without writing an output file. `-lexical-only` restricts
  emission to pure ByteScan `class`/`pattern`/`token` declarations in a
  metadata-free rootless fragment and is mutually exclusive with `-bindings`,
  `-entry-rule`, and `-choice-policy` (see
  [the Go generation specification](specs/go-generation.md)).
- `prosa link FILE` combines an entry grammar and its imports into one flattened
  Prosa source file on stdout.
- `prosa generate-go -in FILE -out FILE.go -package NAME [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only]`
  generates a deterministic ByteScan/LeafKit Go parser, host rule package, or
  (with `-lexical-only`) pure ByteScan matcher package with zero LeafKit imports.
- `yacc2prosa` (`cmd/yacc2prosa`) converts Bison/Yacc `.y`/`.yy` grammars into
  rootless Prosa fragments, host bindings, and JSON conversion reports (see
  [the Bison/Yacc importer guide](yaccimport.md)).
- `peg2prosa` (`cmd/peg2prosa`) converts PEP 617-style `.gram` PEG grammars into
  rootless Prosa fragments, host bindings, and JSON conversion reports (see
  [the PEG importer guide](peg-import.md)).

## Validate grammars

Check a standalone grammar or a rootless host-bound fragment:

```sh
go run ./cmd/prosa check -in examples/assignments/assignments.prosa
go run ./cmd/prosa check -in examples/fragments/counts.prosa
go run ./cmd/prosa check -in examples/calls/call.prosa \
  -select FunctionCall -bindings examples/calls/call.bindings.json
go run ./cmd/prosa check -lexical-only -in examples/fragments/count.prosa -select Number
```

`check` exits 0 when validation succeeds. It writes shadowing warnings to
stderr. Validation errors also go to stderr and exit 1. The command writes
no output files.

For example, check the assignment and call alternatives in the recognition
fixtures:

```sh
go run ./cmd/prosa check -in gogen/testdata/recognition/choices.prosa -select Statement
```

The warning identifies both alternatives, the one-token lookahead budget,
and a witness such as `a()`. The assignment arm commits after reading `a`
and fails at `(`. Factoring the common `Name` prefix lets the choice start
at the distinguishing token. For an uncaptured version, write
`Name ("=" Name | "(" ")")`. Review the captures when factoring a choice
that assigns different field names to the shared operand.

Use the same choice flag and bindings you use for generation. See the
[shadowing analysis contract](specs/shadowing.md) for supported cases and the
[choice examples](generate-go.md#check-prefix-sharing-alternatives) for how
choice policy affects accepted input and captured fields.

## Link grammar fragments

Use a regular file for each grammar source. Put reusable declarations in
`integer.prosa`:

```prosa
class Digit = 0-9
token Integer = Digit+
```

Save the entry beside it as `counts.prosa`:

```prosa
language Counts
import "./integer" as num

root Count = num.Integer->value
```

Run `go run ./cmd/prosa link counts.prosa`. Standard output contains a single
Prosa grammar with the resolved declarations. A backend can use `fragments.Link`
or `fragments.Compile` to consume typed source-resolved expressions, canonical
identities, and spans directly. `ValidationDeclarations` gives the validation
closure. The Go backend derives its emission closure from the selected rule
and options. `Tokens` gives the order of active named tokens.
A standalone lexer also needs the active skips in their written order.
Each backend checks its own supported expressions. See the
[frontend handoff](specs/frontend.md#generator-handoff) for ordering and
emission details.

To compile a rootless fragment from Go, select its public declaration
explicitly:

```go
program, err := fragments.CompileFragment("count.prosa", "Count", map[string]string{
    "Number": "token",
})
// program.Selected is Count; its Number reference identifies a host token.
```

[The executable Count example](../examples/fragments/example_test.go) compiles
one shared fragment both through a diamond import and by direct selection. Run
`go run ./cmd/prosa link examples/fragments/counts.prosa` to inspect its
flattened standalone form. Each import retains a reference to its canonical file
root, even when that file has no grammar root. The
[frontend contract](specs/frontend.md) describes the AST, typed handoff, and
diagnostics; [files and namespaces](specs/grammar.md#files-and-namespaces)
describes the source syntax. Use `fragments.Compile` with `Options` when you
need explicit parser budgets; `ReadWithLimits` provides the same control for one
source snapshot. Repeat counts remain exact decimal strings in the IR, so
backends choose their own numeric limits.

## Generate Go

Use `prosa generate-go` for standalone Go parsers and reusable host rules. See
[the Go generation guide](generate-go.md) for runnable Assignments, shared
fragment composition, and recursive `FunctionCall` examples, host bindings, and
revision-pinned installation.

## Verify changes

Run `make check`. It verifies Go formatting (`gofmt`), vets Go code (`go vet`),
and runs race-enabled Go tests (`go test -race -count=1 ./...`), including
compiling and executing generated Go packages in temporary directories.
