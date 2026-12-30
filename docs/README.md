# Prosa documentation

- [Use Prosa](usage.md): validate grammars, link fragments, and run checks.
- [Generate Go parsers](generate-go.md): standalone ByteScan/LeafKit parsers and host-bound fragments.
- [Generate Rust parsers](generate-rust.md): standalone DFA parsers and host-bound `TokenReader` parsers.
- [Import Bison/Yacc grammars](yaccimport.md): parse `.y` grammars, desugar EBNF lists/nullables, and emit Prosa fragments via `yacc2prosa`.
- [Choose between native authoring and assisted migration](specs/README.md#native-authoring-and-migration).

- [Import Lemon grammars](lemon-import.md): parse Lemon `.y` grammars, model `FindRulePrecedences`, `%token_class`, and `%fallback`, and emit Prosa fragments and bindings via `lemon2prosa`.
- [Import PEG grammars](peg-import.md): parse PEP 617-style `.gram` grammars, preserve literal quote categories and single-token lookaheads, and emit Prosa fragments and bindings via `peg2prosa`.
- [Specifications](specs/README.md): Prosa grammar, ByteScan/LeafKit frontend, and Go generation contracts.
- [Check recognition with the reference evaluator](reference-evaluator.md): corpus eligibility, differential tests, and resource limits.
