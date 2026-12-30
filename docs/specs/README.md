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

- [Parser runtime contract & shared codegen IR](runtime-contract.md):
  language-neutral parser runtime ABI (`TokenReader`/marks, `Node`/`Token`
  tree model, `first`/`longest`/`anyof` choice policies, execution budgets,
  structured diagnostics), shared lowered `codegenir/` contract, and `#71`/`#72`
  interface boundaries.

- [Go generation](go-generation.md): standalone ByteScan/LeafKit parsers,
  reusable fragments, typed host bindings, consuming rootless host recursion,
  and supported grammar coverage.

- [Lemon import](lemon-import.md) specifies allocator metadata, ordered token
  classes, supported nonterminal infix operators, and delimited list lowering.

- [Choice shadowing analysis](shadowing.md) defines the warnings and witnesses
  reported by `prosa check` under bounded first choice.

Current behavior cites source symbols or tests. Update the contract and any
guide or example that restates it together. Additional target languages remain
future backend work over the `fragments` IR.

## Native authoring and migration

A Prosa grammar describes the syntax to recognize and the tree to build.
Authors can specify distinctions that affect meaning, including precedence,
associativity and the intended grouping of alternatives. The compiler and
backend implement the [recognition contract](grammar.md). An author must
be able to write a native grammar without reproducing another parser's
states, stack operations or conflict resolution algorithm.

Native authoring is the primary workflow. A maintainer can also migrate
a grammar by importing supported parts and writing the rest in Prosa.
Automatic translation of a whole source grammar is optional. Each importer
defines its own supported subset. Within that subset its documented
recognition and output guarantees still apply. A conversion that cannot
justify a required decision must report the limitation rather than silently
change the accepted inputs.

Before proposing a language or runtime change, express the smallest
failing case directly in Prosa. Compare complete input acceptance,
rejection, grouping and source spans against the intended behavior.
If the native grammar succeeds, investigate the importer or the consumer's
mapping. If it fails, distinguish a compiler defect from missing expressive
power. An import refusal alone is insufficient grounds for a new primitive.

## Language & Grammar Neutrality

Prosa is a **language- and grammar-neutral** DSL and parser-generator toolchain
with Bison/Yacc, Lemon, and PEG importers.

- The entire Prosa toolchain — grammar (`docs/specs/grammar.md`), CLI
  commands (`cmd/`), shared codegen IR (`codegenir/`), frontend (`fragments/`),
  code generators (`gogen/`, `rustgen/`), scanner DFA compiler (`scannerdfa/`),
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
  (`-select-manifest`). See the [Lemon import specification](lemon-import.md)
  for the detailed lowering boundaries.
- Dialect-specific keyword-table parsers, scanner-lookahead filters,
  indentation lexers, and upstream grammar oracle test suites belong
  exclusively in downstream consumer repositories.
- The recursive AST guard `TestCoreYaccimportNeutrality`
  (`yaccimport/neutrality_test.go`) checks `cmd/`, `codegenir/`, `fragments/`,
  `gogen/`, `rustgen/`, `scannerdfa/`, `yaccimport/`, `lemonimport/`, and
  `pegimport/` (plus `rustgen/runtime.rs.txt`) in default CI. It also rejects
  `dialect/` subdirectories in the three importer packages.
