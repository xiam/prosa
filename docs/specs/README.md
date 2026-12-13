# Specifications

- [Prosa grammar](grammar.md) defines declarations, expression syntax, and tree
  construction for the Prosa DSL. Its [design rationale](grammar.md#design-rationale)
  explains named and inline tokens, token priority, grouping, class references,
  counts, and root node declarations, with recommendations for grammar authors.

- [Prosa frontend](frontend.md): handwritten ByteScan/LeafKit reader, canonical
  import roots, typed expressions, and target-agnostic compiler handoff.

- [Go generation](go-generation.md): standalone ByteScan/LeafKit parsers,
  reusable fragments, typed host bindings, consuming rootless host recursion,
  and supported grammar coverage.

Current behavior cites source symbols or tests. Update the contract and any
guide or example that restates it together. Additional target languages remain
future backend work over the `fragments` IR.

## Language & Grammar Neutrality

Prosa is a **language- and grammar-neutral** DSL, parser-generator toolchain,
and Bison/Yacc & PEG importer:

- The entire Prosa toolchain — grammar (`docs/specs/grammar.md`), CLI
  commands (`cmd/`), frontend (`fragments/`), code generators (`gogen/`),
  Bison/Yacc importer (`yaccimport/`), and PEG importer (`pegimport/`) — MUST
  NOT contain grammar- or dialect-specific keyword tables, scanner-lookahead
  rules, dialect CLI flags, dialect subpackages, or hardcoded production/token
  heuristics for any target language.
- All lowering passes in `yaccimport/` and `pegimport/` operate strictly on
  structural grammar properties (precedence declarations, associativity, SCCs,
  reachability, single-token lookaheads, gather desugaring, direct
  left-recursion elimination, and LR(1)/`FOLLOW` guards) plus grammar-neutral
  JSON inputs such as `CategoryAugmentation` (`-augment`) and `SelectManifest`
  (`-select-manifest`).
- Dialect-specific keyword-table parsers, scanner-lookahead filters,
  indentation lexers, and upstream grammar oracle test suites belong
  exclusively in downstream consumer repositories.
- Whole-toolchain neutrality across `cmd/`, `fragments/`, `gogen/`,
  `yaccimport/`, and `pegimport/` (including forbidding `yaccimport/dialect/`
  and `pegimport/dialect/`) is enforced in default CI by the recursive AST
  guard `TestCoreYaccimportNeutrality` (`yaccimport/neutrality_test.go`).
