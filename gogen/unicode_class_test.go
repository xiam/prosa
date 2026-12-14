package gogen

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/xiam/leafkit/tree"
	f "github.com/xiam/prosa/fragments"
)

func TestUnicodeClassLexicalOnlyImportPreservationAndRuntime(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "uni_lex.prosa", `class IdentStart = {
    \p{L} | \p{Nl} | \p{Other_ID_Start} | "_"
}
class IdentCont = @IdentStart | \p{Nd} | \p{Mn} | \p{Mc} | \p{Pc} | \p{Other_ID_Continue}
class NonIdent = ^@IdentStart
class FoldedLower = i[\p{Ll}]
token AsciiWord = [a-z]+
token DeadUni = [\p{L}]{0} "ok"
token Ident = IdentStart IdentCont*
token InlineUni = [\p{L} | \p{Nd}]+
token FoldedWord = FoldedLower+
`)

	// 1. Selecting an unfolded ASCII token from a grammar that also declares
	// unused Unicode classes must NOT import "unicode" or emit prosaFold.
	asciiProg, err := f.Compile(path, f.Options{Selected: "AsciiWord", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	asciiCode := emit(t, asciiProg, Options{Package: "asciionly", LexicalOnly: true})
	asciiImports := importedPaths(t, asciiCode)
	if slices.Contains(asciiImports, "unicode") {
		t.Fatalf("ASCII-only selection unexpectedly imported unicode: %v\n%s", asciiImports, asciiCode)
	}
	if strings.Contains(string(asciiCode), "prosaFold") {
		t.Fatalf("ASCII-only selection unexpectedly emitted prosaFold:\n%s", asciiCode)
	}

	// 2. A dead {0} repetition around an inline Unicode class must NOT import "unicode".
	deadProg, err := f.Compile(path, f.Options{Selected: "DeadUni", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	deadCode := emit(t, deadProg, Options{Package: "deaduni", LexicalOnly: true})
	if slices.Contains(importedPaths(t, deadCode), "unicode") {
		t.Fatalf("dead {0} Unicode class unexpectedly imported unicode:\n%s", deadCode)
	}

	// 3. Selecting Ident reaches Unicode classes without folding: imports "unicode",
	// emits core.UnicodeTables(unicode.<Table>), and omits prosaFold and leafkit.
	identProg, err := f.Compile(path, f.Options{Selected: "Ident", LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	identCode := emit(t, identProg, Options{Package: "uniident", LexicalOnly: true})
	identImports := importedPaths(t, identCode)
	if !slices.Contains(identImports, "unicode") {
		t.Fatalf("Unicode class selection missing unicode import: %v\n%s", identImports, identCode)
	}
	for _, imp := range identImports {
		if strings.HasPrefix(imp, "github.com/xiam/leafkit") {
			t.Fatalf("lexical-only Unicode output must not import leafkit: %v", identImports)
		}
	}
	identSrc := string(identCode)
	if strings.Contains(identSrc, "func prosaFold(") {
		t.Fatalf("unfolded Unicode class selection unexpectedly emitted prosaFold:\n%s", identSrc)
	}
	for _, want := range []string{
		"core.UnicodeTables(unicode.L)",
		"core.UnicodeTables(unicode.Nl)",
		"core.UnicodeTables(unicode.Other_ID_Start)",
		"core.UnicodeTables(unicode.Nd)",
		"core.UnicodeTables(unicode.Mn)",
		"core.UnicodeTables(unicode.Mc)",
		"core.UnicodeTables(unicode.Pc)",
		"core.UnicodeTables(unicode.Other_ID_Continue)",
	} {
		if !strings.Contains(identSrc, want) {
			t.Fatalf("missing %q in generated code:\n%s", want, identSrc)
		}
	}

	// 4. Emit full lexical-only package and execute runtime membership + scanning tests.
	allProg, err := f.Compile(path, f.Options{LexicalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	allCode := emit(t, allProg, Options{Package: "unilex", LexicalOnly: true})
	runGenerated(t, map[string]string{
		"rules.go": string(allCode),
		"rules_test.go": `package unilex

import (
	"io"
	"strings"
	"testing"

	scan "github.com/xiam/bytescan"
)

func TestUnicodeClassesRuntime(t *testing.T) {
	// IdentStart: L, Nl (U+2160), Other_ID_Start (U+2118), '_'
	for _, r := range []rune{'a', 'Z', '_', 'α', '日', '\u2160', '\u2118'} {
		if !ProsaIdentStart()(r) {
			t.Errorf("IdentStart missed %U (%q)", r, r)
		}
		if ProsaNonIdent()(r) {
			t.Errorf("NonIdent unexpectedly matched %U (%q)", r, r)
		}
	}
	for _, r := range []rune{'0', '+', ' ', '\u0660', '\u0301'} {
		if ProsaIdentStart()(r) {
			t.Errorf("IdentStart unexpectedly matched %U (%q)", r, r)
		}
		if !ProsaNonIdent()(r) {
			t.Errorf("NonIdent missed %U (%q)", r, r)
		}
	}

	// IdentCont: IdentStart | Nd (U+0660) | Mn (U+0301) | Mc (U+0903) | Pc (U+203F) | Other_ID_Continue (U+00B7)
	for _, r := range []rune{'0', '\u0660', '\u0301', '\u0903', '\u203F', '\u00B7'} {
		if !ProsaIdentCont()(r) {
			t.Errorf("IdentCont missed %U", r)
		}
	}

	// FoldedLower: i[\p{Ll}] matches both lowercase and uppercase equivalents.
	for _, r := range []rune{'a', 'A', 'α', 'Α'} {
		if !ProsaFoldedLower()(r) {
			t.Errorf("FoldedLower missed %U (%q)", r, r)
		}
	}
	if ProsaFoldedLower()('0') {
		t.Error("FoldedLower unexpectedly matched '0'")
	}

	// Scan multi-script identifiers with combining marks and Unicode digits.
	input := "αβ1 \u2160\u0660 \u2118e\u0301\u00B7"
	sc := scan.New(strings.NewReader(input))
	sc.MustAddRule("IDENT", ProsaIdent())
	sc.MustAddRule("WS", func(s scan.Symbol) (scan.Rule, scan.State) {
		if !s.IsEOF() && s.Rune() == ' ' {
			return nil, scan.StateAccept
		}
		return nil, scan.StateReject
	})
	var got []string
	for {
		tok, err := sc.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if tok.Type() == "IDENT" {
			got = append(got, tok.Text())
		}
	}
	want := []string{"αβ1", "\u2160\u0660", "\u2118e\u0301\u00B7"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("token %d: got %q, want %q", i, got[i], want[i])
		}
	}
}
`,
	})
}

func TestUnicodeClassStandaloneRuntime(t *testing.T) {
	dir := t.TempDir()
	path := put(t, dir, "uni_standalone.prosa", `language UniLang
skip WS = [\p{Pattern_White_Space}]+
class Start = \p{L} | "_"
class Cont = @Start | \p{Nd}
token Ident = Start Cont*
root File = Ident->items ("," Ident->items)*
`)
	code := emit(t, compile(t, path, "", nil), Options{Package: "unistandalone"})
	runGenerated(t, map[string]string{
		"parser.go": string(code),
		"parser_test.go": `package unistandalone

import "testing"

func TestStandaloneUnicodeParse(t *testing.T) {
	root, err := Parse("uni", "α1, 日本語2, _ok")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	items := root.Fields["items"]
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	want := []string{"α1", "日本語2", "_ok"}
	for i, w := range want {
		if items[i].Token.Text != w {
			t.Errorf("item %d: got %q, want %q", i, items[i].Token.Text, w)
		}
	}
}
`,
	})
}

func TestUnicodeClassGogenValidationRejectsUnknownName(t *testing.T) {
	span := tree.Span{Source: "synthetic.prosa", Start: 10, End: 21}
	decl := f.Declaration{
		File:     "synthetic.prosa",
		Name:     "Bad",
		Kind:     "class",
		FlatName: "Bad",
		Line:     1,
		ID:       f.Identity{File: "synthetic.prosa", Name: "Bad"},
		Span:     span,
		Expression: &f.Expr{
			Kind: f.UnicodeClass,
			Span: span,
			Text: "NoSuchProp",
		},
		Active:     true,
		TokenOrder: -1,
	}
	prog := &f.Program{
		Files:                  []*f.Definition{{Path: "synthetic.prosa", Source: "class Bad = \\p{NoSuchProp}\n"}},
		Selected:               &decl,
		AllDeclarations:        []*f.Declaration{&decl},
		Declarations:           []f.Declaration{decl},
		ValidationDeclarations: []f.Declaration{decl},
	}
	_, err := Generate(prog, Options{Package: "baduni", LexicalOnly: true})
	var diag *f.Diagnostic
	if !errors.As(err, &diag) || !strings.Contains(diag.Message, `unknown Unicode class "NoSuchProp"`) {
		t.Fatalf("expected defining-file Diagnostic for unknown Unicode class, got %v", err)
	}
}
