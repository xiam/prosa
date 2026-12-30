# Generate Rust parsers

Generate a self-contained Rust 2021 parser for the runnable Assignments grammar
from the repository root:

```sh
mkdir -p build/assignments
go run ./cmd/prosa generate-rust \
  -in examples/assignments/assignments.prosa \
  -out build/assignments/parser.rs
```

The generated file uses only the Rust standard library (`std`) and compiles
cleanly with `rustc --edition 2021 -D warnings`. Regenerating replaces the
selected output file deterministically; edit the `.prosa` source or generator
sources (`rustgen/`), then regenerate. If generation fails, an existing `-out`
file is left untouched.

## CLI flags

```sh
prosa generate-rust -in FILE -out FILE.rs \
  [-mode standalone|host] \
  [-select NAME | -entry-rule NAME] \
  [-choice-policy first|longest] \
  [-lookahead N] \
  [-unbounded-lookahead] \
  [-max-input-bytes N] \
  [-max-token-bytes N] \
  [-max-steps N] \
  [-max-depth N]
```

- `-in FILE`: entry `.prosa` grammar or rootless fragment (required).
- `-out FILE.rs`: destination Rust source file (required).
- `-mode standalone|host`: selects standalone DFA lexer + parser (default:
  `standalone`) or host-bound `TokenReader` parser (`host`).
- `-select NAME`: selects a declaration in a rootless fragment (mutually
  exclusive with `-entry-rule`).
- `-entry-rule NAME`: selects a declaration in a rooted entry file (mutually
  exclusive with `-select`).
- `-choice-policy first|longest`: sets the default choice policy (defaults to
  `first`).
- `-lookahead N` / `-unbounded-lookahead`: configures default lookahead token
  budget or unbounded backtracking.
- `-max-input-bytes N`, `-max-token-bytes N`, `-max-steps N`, `-max-depth N`:
  configures default scanner and parser execution budgets (`0` leaves the
  corresponding budget at its runtime default). `-max-input-bytes` and
  `-max-token-bytes` apply to `standalone` mode only and are rejected when
  `-mode host` is selected.

## Standalone vs. host-bound modes

### Standalone mode (`-mode standalone`, default)

Standalone output embeds a compiled table-driven UTF-8 DFA lexer (`scannerdfa`)
together with the parser runtime. Call `parse_str` or `parse_bytes` directly:

```rust
let node = parse_str("input.prosa", "x=12,y=x")?;
assert_eq!(node.kind, "File");
```

`parse_str` and `parse_bytes` validate UTF-8, skip `skip` declarations while
preserving 0-based half-open UTF-8 byte spans `[start, end)` on all tokens and
nodes, and return `Result<Node, ParseError>`.

### Host-bound mode (`-mode host`)

Host-bound output omits the DFA lexer and emits `parse_reader` wired to
the generated `TokenReader` trait. Implement `TokenReader` to supply tokens
from an external lexer:

```rust
struct MyReader { /* ... */ }

impl TokenReader for MyReader {
    fn begin(&mut self) -> (SourceId, Mark) {
        ("input.txt".to_string(), Mark::new(0))
    }

    fn read(&mut self, mark: Mark, _request: &ReadRequest) -> Result<Read, Diagnostic> {
        // Return Read::token(token, Mark::new(token.span.end)) or Read::eof(mark)
        todo!()
    }
}

let node = parse_reader(&mut reader)?;
```

## Supported feature matrix

Generated Rust parsers implement the shared lowered IR (`codegenir/`) and
[parser runtime contract](specs/runtime-contract.md):

- **Lexical (standalone mode):** `class`, `pattern`, `token`, `skip`, inline
  literals, Unicode character classes, longest-match with declaration-order
  tie-breaking, and exact UTF-8 byte spans.
- **Parser rules:** `root`, `node`, `expr` (prefix/infix/postfix operators,
  precedence powers, left/right/non-associative rules, and postfix tails),
  `anyof` (packed `$ambiguity` nodes when multiple readings survive), and
  directly recursive lists (`List = List "," Item | Item`).
- **Expressions:** sequences, choices (`first` and `longest` policies),
  optional (`?`), zero-or-more (`*`), one-or-more (`+`), exact counts (`{N}`),
  named captures (`->field`), and positive/negative single-token lookahead
  (`&` / `!`).

## Execution budgets and structured diagnostics

Budgets set via CLI flags become the generated parser's default limits. At
runtime, `ParseError` distinguishes structured input diagnostics from resource
exhaustion:

- `ParseError::Diagnostic(Diagnostic)`: carries `stage` (`DiagnosticStage::Lex`
  or `DiagnosticStage::Parse`), `span` (`Span { source, start, end }`), and a
  message.
- `ParseError::Limit(LimitError)`: reported when `MaxInputBytes`,
  `MaxTokenBytes`, `MaxSteps`, or `MaxDepth` is exceeded.

## Explicit exclusions and current limits

- **No JSON host-binding schema (`-bindings`):** `generate-rust` does not
  consume Go-specific `-bindings` files or host guard expressions. In `-mode
  host`, the host implements `TokenReader` directly.
- **No `-lexical-only` mode:** `generate-rust` currently supports `standalone`
  and `host` modes only.
- **No error recovery sites:** scoped `RecoverySite` repair is not yet exposed
  for generated Rust parsers.
- **Single-file output:** `generate-rust` emits one self-contained `.rs` file
  with no external crate dependencies.
