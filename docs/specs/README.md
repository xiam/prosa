# Specifications

- [Prosa grammar](grammar.md) defines declarations, expression syntax, and tree
  construction for the Prosa DSL. Its recognition contract records the
  pinned Go backend's token commitment, lookahead, repetition and failure
  categories, with [worked UTF-8 traces](grammar.md#worked-recognition-traces).
  Its [design rationale](grammar.md#design-rationale) explains named and
  inline tokens, token priority, grouping, class references,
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

Prosa is a **language- and grammar-neutral** DSL and parser-generator toolchain
with Bison/Yacc, Lemon, and PEG importers.

- The entire Prosa toolchain — grammar (`docs/specs/grammar.md`), CLI
  commands (`cmd/`), frontend (`fragments/`), code generators (`gogen/`),
  Bison/Yacc importer (`yaccimport/`), Lemon importer (`lemonimport/`), and
  PEG importer (`pegimport/`) — MUST NOT contain grammar- or dialect-specific
  keyword tables, scanner-lookahead rules, dialect CLI flags, dialect
  subpackages, or hardcoded production/token heuristics for any target language.
- Lowering passes in `yaccimport/`, `lemonimport/`, and `pegimport/` operate
  strictly on structural grammar properties and grammar-neutral JSON inputs.
  These properties include precedence declarations, associativity, SCCs,
  reachability, single-token lookaheads, gather desugaring, direct
  left-recursion elimination, LR(1)/`FOLLOW` guards, and LALR(1) action tables.
  The JSON inputs include
  `CategoryAugmentation` (`-augment`) and `SelectManifest`
  (`-select-manifest`). See the [Lemon import guide](../lemon-import.md) for
  the supported Lemon syntax and lowering boundaries.
- Dialect-specific keyword-table parsers, scanner-lookahead filters,
  indentation lexers, and upstream grammar oracle test suites belong
  exclusively in downstream consumer repositories.
- The recursive AST guard `TestCoreYaccimportNeutrality`
  (`yaccimport/neutrality_test.go`) checks `cmd/`, `fragments/`, `gogen/`,
  `yaccimport/`, `lemonimport/`, and `pegimport/` in default CI. It also
  rejects `dialect/` subdirectories in the three importer packages.
