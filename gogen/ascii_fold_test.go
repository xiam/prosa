package gogen

import (
	"slices"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
)

func TestASCIIFoldLexicalOnlyNoUnicodeImportAndRuntime(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "ascii_fold.prosa", `class Base = a-z | "é"
class FoldedRange = ascii:[a-z]
class FoldedScalar = ascii:"K"
class FoldedRef = ascii:[@Base]
class OuterComp = ^ascii:[a-z]
class InnerComp = ascii:[^a]
class UniFoldedRange = i[a-z]
pattern EmptyASCII = ascii:""
pattern PureLit = ascii:"</Tag1>"
pattern ExactNonASCII = ascii:"café"
pattern NoASCII = ascii:"123-é"
pattern HelperNameTrap = "prosaASCIIFold("
token KeyK = ascii:"K"
token KeyS = ascii:"s"
token KeyTag = PureLit
token KeyCafe = ExactNonASCII
token KeyNoASCII = NoASCII
token KeyEmptyPrefix = EmptyASCII ascii:"ok"
token UniK = i"K"
token UniS = i"s"
token UniCafe = i"café"
`)

	// 1. Selecting only ASCII-folded literal tokens must emit neither "unicode",
	// nor core.LiteralIgnoreCase, nor prosaFold, nor prosaASCIIFold.
	litProg, err := f.Compile(path, f.Options{Selected: "KeyTag", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	litCode := emit(t, litProg, Options{Package: "asciilit", LexicalOnly: true})
	litSrc := string(litCode)
	for _, imp := range importedPaths(t, litCode) {
		if imp == "unicode" || strings.HasPrefix(imp, "github.com/xiam/leafkit") {
			t.Fatalf("ASCII-folded literal selection imported forbidden package %q:\n%s", imp, litSrc)
		}
	}
	for _, forbidden := range []string{"core.LiteralIgnoreCase", "prosaFold", "prosaASCIIFold"} {
		if strings.Contains(litSrc, forbidden) {
			t.Fatalf("ASCII-folded literal selection unexpectedly contained %q:\n%s", forbidden, litSrc)
		}
	}

	// 2. Literal text containing "prosaASCIIFold(" must not trigger helper emission.
	trapProg, err := f.Compile(path, f.Options{Selected: "HelperNameTrap", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	trapSrc := string(emit(t, trapProg, Options{Package: "trap", LexicalOnly: true}))
	if strings.Contains(trapSrc, "func prosaASCIIFold(") {
		t.Fatalf("literal text triggered prosaASCIIFold helper:\n%s", trapSrc)
	}

	// 3. Selecting an ASCII-folded class emits prosaASCIIFold with zero "unicode" import.
	clsProg, err := f.Compile(path, f.Options{Selected: "FoldedRef", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	clsCode := emit(t, clsProg, Options{Package: "asciicls", LexicalOnly: true})
	clsSrc := string(clsCode)
	if slices.Contains(importedPaths(t, clsCode), "unicode") {
		t.Fatalf("ASCII-folded class selection imported unicode:\n%s", clsSrc)
	}
	if !strings.Contains(clsSrc, "func prosaASCIIFold(") {
		t.Fatalf("ASCII-folded class selection missing prosaASCIIFold:\n%s", clsSrc)
	}
	if strings.Contains(clsSrc, "func prosaFold(") || strings.Contains(clsSrc, "core.LiteralIgnoreCase") {
		t.Fatalf("ASCII-folded class selection emitted Unicode folding:\n%s", clsSrc)
	}

	// 4. Compile a pure ASCII-folded lexical-only file (all ASCII forms, no i/Unicode)
	// and verify zero "unicode" import, zero core.LiteralIgnoreCase, and exact runtime behavior.
	purePath := put(t, dir, "pure_ascii.prosa", `class Base = a-z | "é"
class FoldedRange = ascii:[a-z]
class FoldedScalar = ascii:"K"
class FoldedRef = ascii:[@Base]
class OuterComp = ^ascii:[a-z]
class InnerComp = ascii:[^a]
pattern EmptyASCII = ascii:""
token KeyK = ascii:"K"
token KeyS = ascii:"s"
token KeyTag = ascii:"</Tag1>"
token KeyCafe = ascii:"café"
token KeyNoASCII = ascii:"123-é"
token KeyEmptyPrefix = EmptyASCII ascii:"ok"
token Word = ascii:[a-z]+
`)
	pureProg, err := f.Compile(purePath, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	pureCode := emit(t, pureProg, Options{Package: "pureascii", LexicalOnly: true})
	pureSrc := string(pureCode)
	for _, imp := range importedPaths(t, pureCode) {
		if imp == "unicode" || strings.HasPrefix(imp, "github.com/xiam/leafkit") {
			t.Fatalf("pure ASCII lexical-only imported forbidden package %q:\n%s", imp, pureSrc)
		}
	}
	if strings.Contains(pureSrc, "core.LiteralIgnoreCase") || strings.Contains(pureSrc, "func prosaFold(") {
		t.Fatalf("pure ASCII lexical-only emitted Unicode folding:\n%s", pureSrc)
	}

	// 5. Compile both pure ASCII and full (ASCII + Unicode i) packages and run runtime tests.
	allProg, err := f.Compile(path, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	allCode := emit(t, allProg, Options{Package: "allfold", LexicalOnly: true})

	runGenerated(t, map[string]string{
		"rules.go": string(allCode),
		"rules_test.go": `package allfold

import (
	"io"
	"strings"
	"testing"

	scan "github.com/xiam/bytescan"
)

func matchFull(rule scan.Rule, input string) bool {
	lx := scan.New(strings.NewReader(input))
	lx.MustAddRule("M", rule)
	tok, err := lx.Next()
	if err != nil || tok.Type() != "M" || tok.Text() != input {
		return false
	}
	_, err = lx.Next()
	return err == io.EOF
}

func TestASCIIFoldClassesAndLiterals(t *testing.T) {
	// ascii:[a-z] folds ASCII only, rejecting Kelvin sign U+212A and long s U+017F.
	for _, r := range []rune{'a', 'z', 'A', 'Z', 'k', 'K', 's', 'S'} {
		if !ProsaFoldedRange()(r) {
			t.Errorf("FoldedRange missed %q", r)
		}
	}
	for _, r := range []rune{'\u212A', '\u017F', '0', 'é', 'É'} {
		if ProsaFoldedRange()(r) {
			t.Errorf("FoldedRange unexpectedly matched %U (%q)", r, r)
		}
	}

	// Contrast with Unicode i[a-z], which DOES match U+212A and U+017F.
	for _, r := range []rune{'k', 'K', '\u212A', 's', 'S', '\u017F'} {
		if !ProsaUniFoldedRange()(r) {
			t.Errorf("UniFoldedRange missed %U (%q)", r, r)
		}
	}

	// ascii:"K" as a class folds K/k only, rejecting U+212A.
	if !ProsaFoldedScalar()('K') || !ProsaFoldedScalar()('k') || ProsaFoldedScalar()('\u212A') {
		t.Fatal("FoldedScalar mismatch")
	}

	// ascii:[@Base] folds ASCII a-z <-> A-Z and keeps non-ASCII "é" exact (rejecting "É").
	for _, r := range []rune{'a', 'A', 'z', 'Z', 'é'} {
		if !ProsaFoldedRef()(r) {
			t.Errorf("FoldedRef missed %q", r)
		}
	}
	for _, r := range []rune{'É', '\u212A', '\u017F', '0'} {
		if ProsaFoldedRef()(r) {
			t.Errorf("FoldedRef unexpectedly matched %U (%q)", r, r)
		}
	}

	// ^ascii:[a-z] complements the ASCII-folded set, so U+212A and U+017F ARE matched.
	for _, r := range []rune{'\u212A', '\u017F', '0', 'é'} {
		if !ProsaOuterComp()(r) {
			t.Errorf("OuterComp missed %U (%q)", r, r)
		}
	}
	for _, r := range []rune{'a', 'A', 'k', 'K', 's', 'S'} {
		if ProsaOuterComp()(r) {
			t.Errorf("OuterComp unexpectedly matched %q", r)
		}
	}

	// ascii:[^a] folds the complemented set: 'a' folds to 'A' which is in [^a], so both match.
	if !ProsaInnerComp()('a') || !ProsaInnerComp()('A') || !ProsaInnerComp()('b') {
		t.Fatal("InnerComp mismatch")
	}

	// ASCII-folded literals vs Unicode-folded literals.
	if !matchFull(ProsaKeyK(), "K") || !matchFull(ProsaKeyK(), "k") || matchFull(ProsaKeyK(), "\u212A") {
		t.Fatal("KeyK mismatch")
	}
	if !matchFull(ProsaUniK(), "K") || !matchFull(ProsaUniK(), "k") || !matchFull(ProsaUniK(), "\u212A") {
		t.Fatal("UniK mismatch")
	}
	if !matchFull(ProsaKeyS(), "s") || !matchFull(ProsaKeyS(), "S") || matchFull(ProsaKeyS(), "\u017F") {
		t.Fatal("KeyS mismatch")
	}
	if !matchFull(ProsaUniS(), "s") || !matchFull(ProsaUniS(), "S") || !matchFull(ProsaUniS(), "\u017F") {
		t.Fatal("UniS mismatch")
	}
	if !matchFull(ProsaKeyTag(), "</tag1>") || !matchFull(ProsaKeyTag(), "</TAG1>") || !matchFull(ProsaKeyTag(), "</TaG1>") || matchFull(ProsaKeyTag(), "</tag2>") {
		t.Fatal("KeyTag mismatch")
	}
	if !matchFull(ProsaKeyCafe(), "café") || !matchFull(ProsaKeyCafe(), "CAFé") || matchFull(ProsaKeyCafe(), "cafÉ") {
		t.Fatal("KeyCafe mismatch")
	}
	if !matchFull(ProsaUniCafe(), "cafÉ") {
		t.Fatal("UniCafe should match cafÉ under Unicode folding")
	}
	if !matchFull(ProsaKeyNoASCII(), "123-é") || matchFull(ProsaKeyNoASCII(), "123-É") {
		t.Fatal("KeyNoASCII mismatch")
	}
	if !matchFull(ProsaKeyEmptyPrefix(), "OK") || !matchFull(ProsaKeyEmptyPrefix(), "ok") {
		t.Fatal("KeyEmptyPrefix mismatch")
	}
}
`,
	})
}

func TestASCIIFoldStandaloneAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "standalone.prosa", `language AsciiDemo
class Hex = ascii:[a-f] | 0-9
token Tag = ascii:"tag"
token HexWord = Hex+
skip WS = [" "]+
root Main = Tag->tag HexWord->hex
`)
	prog, err := f.Link(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	code := emit(t, prog, Options{Package: "asciidemo"})
	src := string(code)
	if !strings.Contains(src, "func prosaASCIIFold(") {
		t.Fatalf("standalone grammar using ascii:[...] missing prosaASCIIFold:\n%s", src)
	}
	if slices.Contains(importedPaths(t, code), "unicode") {
		t.Fatalf("standalone ASCII-only grammar unexpectedly imported unicode:\n%s", src)
	}
	for _, forbidden := range []string{"func prosaFold(", "unicode.SimpleFold", "core.LiteralIgnoreCase"} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("standalone ASCII-only grammar unexpectedly contained %q:\n%s", forbidden, src)
		}
	}
	runGenerated(t, map[string]string{
		"parser.go": string(code),
		"parser_test.go": `package asciidemo

import "testing"

func TestStandaloneASCIIFold(t *testing.T) {
	root, err := Parse("in", "TaG aF09")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if root.Fields["tag"][0].Token.Text != "TaG" || root.Fields["hex"][0].Token.Text != "aF09" {
		t.Fatalf("unexpected captures: %+v", root.Fields)
	}
	// Kelvin sign or long s must not match ascii:"tag" or ascii:[a-f].
	if _, err := Parse("bad", "ta\u212A a0"); err == nil {
		t.Fatal("expected Parse failure on non-ASCII fold")
	}
}
`,
	})

	// Standalone grammar WITHOUT ascii:[...] must NOT emit prosaASCIIFold (byte-identical preservation).
	plainPath := put(t, dir, "plain.prosa", `language Plain
token Word = [a-z]+
root Main = Word
`)
	plainProg, err := f.Link(plainPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	plainCode := emit(t, plainProg, Options{Package: "plain"})
	if strings.Contains(string(plainCode), "prosaASCIIFold") {
		t.Fatalf("plain standalone grammar unexpectedly emitted prosaASCIIFold:\n%s", plainCode)
	}

	// Nullable token with ascii:"" must be rejected.
	nullPath := put(t, dir, "nullable.prosa", `token Empty = ascii:""
`)
	nullProg, err := f.Compile(nullPath, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(nullProg, Options{Package: "nullable", LexicalOnly: true}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("expected nullable token error for ascii:\"\", got %v", err)
	}

	// ByteScan preflight limit check applies to ascii:"..." compositions too.
	hugePath := put(t, dir, "huge.prosa", `pattern Step = ascii:"abcdefghij"{1000}
token Huge = Step{1000}
`)
	hugeProg, err := f.Compile(hugePath, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(hugeProg, Options{Package: "huge", LexicalOnly: true}); err == nil || !strings.Contains(err.Error(), "unsupported ByteScan lexical composition") {
		t.Fatalf("expected ByteScan preflight limit error, got %v", err)
	}
}
