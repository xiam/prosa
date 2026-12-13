# Prosa

Prosa describes how text becomes an abstract syntax tree (AST). It parses
`.prosa` grammars with ByteScan and LeafKit into a resolved, target-agnostic
intermediate representation (`fragments`) and generates ByteScan/LeafKit Go
parsers, host-bound grammar rules, and pure ByteScan `-lexical-only` matchers
(`gogen`). It also ships strictly language-neutral grammar importers for
Bison/Yacc (`yacc2prosa`) and PEP 617-style PEG (`peg2prosa`) grammars.
Additional target languages are planned as future backends over the same IR.

## Grammar syntax

In Prosa, `//` starts a line comment, `class` matches single characters,
`pattern` combines lexical matches, `token` identifies leaves, `skip` discards
trivia (whitespace or comments), and `node` assembles leaves and child nodes
into a tree. A standalone language declares `language` and one `root`; a
reusable fragment omits both and can be imported or compiled directly with
`-select`.

### Standalone language

```prosa
// Standalone language grammar with lexical and syntax rules.
language Assignments

class Letter = a-z | A-Z
pattern Word = Letter+
token Name = Word

// Capture Name leaves into named fields on the root node.
root Assignment = Name->target "=" Name->value
```

For `x=y`, this grammar describes an `Assignment` with two `Name` leaves:
`target` holds `x` and `value` holds `y`. The inline `"="` matches the
separator.

### Reusable fragment

```prosa
// Rootless fragment: no language or root header; importable or selected via -select.
token Number = [0-9]+
node Count = Number->value
```

Another grammar can import that fragment (`import "./count.prosa" as shared`)
and reference `shared.Count`, or a host project can compile it directly with
`prosa generate-go -select Count` (see
[examples/fragments/count.prosa](examples/fragments/count.prosa) and
[examples/calls/call.prosa](examples/calls/call.prosa)). See the
[grammar specification](docs/specs/grammar.md) for the formal syntax and design
rationale.

## Quick start

Install Go 1.23 or later. From the module root:

```sh
# Validate a standalone grammar or a rootless host-bound fragment
go run ./cmd/prosa check -in examples/assignments/assignments.prosa
go run ./cmd/prosa check -in examples/fragments/counts.prosa
go run ./cmd/prosa check -in examples/calls/call.prosa \
  -select FunctionCall -bindings examples/calls/call.bindings.json

# Link imports into a flattened standalone grammar
go run ./cmd/prosa link examples/fragments/counts.prosa

# Generate a standalone ByteScan/LeafKit Go parser
mkdir -p build/assignments
go run ./cmd/prosa generate-go \
  -in examples/assignments/assignments.prosa \
  -out build/assignments/parser.go -package assignments

# Check or generate pure ByteScan lexical matchers (zero LeafKit imports)
go run ./cmd/prosa check -lexical-only -in examples/fragments/count.prosa -select Number

# Convert minimal Bison/Yacc and PEG grammars into rootless Prosa fragments
mkdir -p build/importers
printf '%%token ID\n%%%%\nstart: ID ;\n%%%%\n' > build/importers/sample.y
go run ./cmd/yacc2prosa -in build/importers/sample.y -roots start -out build/importers/sample_yacc.prosa
printf 'start: NAME ENDMARKER\n' > build/importers/sample.gram
go run ./cmd/peg2prosa -in build/importers/sample.gram -roots start -out build/importers/sample_peg.prosa
```

Generated Go files are deterministic build artifacts that depend on ByteScan
v0.7.0 and LeafKit v0.1.1 (or ByteScan v0.7.0 only with `-lexical-only`), with
no runtime dependency on Prosa. Never hand-edit generated output.

Run `make check` to validate formatting, run `go vet`, and execute race-enabled
tests (including compiling and running generated Go packages). See
[the usage guide](docs/usage.md), [the Go generation guide](docs/generate-go.md),
[the Bison/Yacc importer guide](docs/yaccimport.md),
[the PEG importer guide](docs/peg-import.md),
and [the specifications](docs/specs/README.md) for details and current limits.

## License

MIT. See [LICENSE.md](LICENSE.md).
