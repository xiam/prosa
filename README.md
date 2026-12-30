# Prosa — Parse Anything

Describe the language you want to read. Prosa turns your rules into a Go or
Rust parser that builds a syntax tree.

## Read an assignment

Suppose you want to read `color=blue`. The two words look alike. Their
positions tell you which one names the setting and which one gives its value.

Save this grammar as `assignment.prosa` in the repository root.

```prosa
language Assignments

class Letter = a-z | A-Z
pattern Word = Letter+
token Name = Word

root Assignment = Name->target "=" Name->value
```

A `Word` contains one or more letters. The last line names the two parts
of the assignment. For `color=blue`, the resulting syntax tree looks like this:

```text
Assignment
  target  Name "color"
  value   Name "blue"
```

The grammar matches the equals sign without keeping it as a field.
It accepts one assignment. Numbers, spaces and lists of assignments are
outside these rules.

## Check the grammar

With Go 1.23 or later, run this command from the repository root.

```sh
go run ./cmd/prosa check -in assignment.prosa
```

This example passes silently. A successful check exits with status 0
and can still print warnings to standard error.
To read input, [generate a Go parser](docs/generate-go.md). That guide
uses a [larger grammar](examples/assignments/assignments.prosa) that
accepts lists such as `x=12,y=x` and calls the first field `name`.

Generated parsers use [ByteScan](https://github.com/xiam/bytescan) and
[LeafKit](https://github.com/xiam/leafkit). Your application can use the
generated Go package without installing Prosa. Change the grammar and
regenerate the code whenever the rules change.

## Where to go next

- [Generate a Rust parser](docs/generate-rust.md) in standalone DFA mode or
  host-bound `TokenReader` mode with zero external crate dependencies.
- [Check a grammar](docs/usage.md#validate-grammars) for alternatives that
  a shared prefix makes unreachable. The warning shows an example input.
- [Write a recursive list](docs/generate-go.md#generate-a-directly-recursive-list)
  with a separator that belongs to the list.
- [Recover a missing field](docs/generate-go.md#report-diagnostics-and-recover-one-field)
  or [limit scanner and parser work](docs/generate-go.md#bound-generated-scanning-and-parsing).
- [Reuse part of a grammar](docs/usage.md) by importing a fragment or
  selecting a rule for a host application.
- [Generate lexical matchers](docs/generate-go.md) with `-lexical-only`
  when you need ByteScan rules without a parse tree.
- Import an existing [Bison/Yacc grammar](docs/yaccimport.md),
  [Lemon grammar](docs/lemon-import.md), or
  [PEG grammar](docs/peg-import.md).
- Read the [grammar specification](docs/specs/grammar.md) for exact syntax
  and the [specifications index](docs/specs/README.md) for current limits.

Run `make check` before contributing a change.

## License

MIT. See [LICENSE.md](LICENSE.md).
