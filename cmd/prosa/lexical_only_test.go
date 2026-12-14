package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckAndGenerateLexicalOnlyCLI(t *testing.T) {
	dir := t.TempDir()
	src := `class Ctrl = "\x00"-"\x1f" | "\x7f"
pattern Word = [a-z | A-Z]+
token Ident = Word
`
	in := filepath.Join(dir, "lex.prosa")
	out := filepath.Join(dir, "lex_gen.go")
	if err := os.WriteFile(in, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", in, "-lexical-only"}); err != nil {
		t.Fatalf("check -lexical-only failed: %v", err)
	}
	if err := run([]string{"generate-go", "-in", in, "-out", out, "-package", "lexcli", "-lexical-only"}); err != nil {
		t.Fatalf("generate-go -lexical-only failed: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "func ProsaCtrl()") || !strings.Contains(text, "func ProsaIdent()") {
		t.Fatalf("missing generated functions:\n%s", text)
	}
	if strings.Contains(text, "leafkit") || strings.Contains(text, `"unicode"`) {
		t.Fatalf("unexpected leafkit or unicode import:\n%s", text)
	}

	// Conflicting flags must fail cleanly.
	for _, args := range [][]string{
		{"check", "-in", in, "-lexical-only", "-choice-policy", "longest"},
		{"check", "-in", in, "-lexical-only", "-entry-rule", "Ident"},
		{"generate-go", "-in", in, "-out", out, "-package", "lexcli", "-lexical-only", "-bindings", filepath.Join(dir, "b.json")},
	} {
		if err := run(args); err == nil {
			t.Fatalf("expected error for conflicting args %v", args)
		}
	}
}

func TestUnicodeClassCLI(t *testing.T) {
	dir := t.TempDir()
	src := `class IdentStart = \p{L} | \p{Nl} | \p{Other_ID_Start} | "_"
class IdentCont = @IdentStart | \p{Nd} | \p{Mn} | \p{Mc} | \p{Pc} | \p{Other_ID_Continue}
token AsciiOnly = [a-z]+
token UniIdent = IdentStart IdentCont*
`
	in := filepath.Join(dir, "uni.prosa")
	asciiOut := filepath.Join(dir, "ascii_gen.go")
	uniOut := filepath.Join(dir, "uni_gen.go")
	if err := os.WriteFile(in, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"check", "-in", in, "-lexical-only"}); err != nil {
		t.Fatalf("check -lexical-only with Unicode classes failed: %v", err)
	}

	// Selecting AsciiOnly must not import "unicode".
	if err := run([]string{"generate-go", "-in", in, "-select", "AsciiOnly", "-out", asciiOut, "-package", "asciicli", "-lexical-only"}); err != nil {
		t.Fatalf("generate-go -select AsciiOnly failed: %v", err)
	}
	asciiGot, err := os.ReadFile(asciiOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(asciiGot), `"unicode"`) {
		t.Fatalf("AsciiOnly selection unexpectedly imported unicode:\n%s", asciiGot)
	}

	// Selecting UniIdent must import "unicode" and emit core.UnicodeTables(unicode.*).
	if err := run([]string{"generate-go", "-in", in, "-select", "UniIdent", "-out", uniOut, "-package", "unicli", "-lexical-only"}); err != nil {
		t.Fatalf("generate-go -select UniIdent failed: %v", err)
	}
	uniGot, err := os.ReadFile(uniOut)
	if err != nil {
		t.Fatal(err)
	}
	uniText := string(uniGot)
	if !strings.Contains(uniText, `"unicode"`) || !strings.Contains(uniText, "core.UnicodeTables(unicode.Other_ID_Start)") {
		t.Fatalf("UniIdent selection missing unicode import or UnicodeTables:\n%s", uniText)
	}

	// Unknown Unicode class fails check and generate-go without clobbering prior output.
	badIn := filepath.Join(dir, "bad_uni.prosa")
	if err := os.WriteFile(badIn, []byte("class Bad = \\p{NotReal}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", badIn, "-lexical-only"}); err == nil || !strings.Contains(err.Error(), `unknown Unicode class "NotReal"`) {
		t.Fatalf("expected unknown Unicode class error from check, got %v", err)
	}
	if err := run([]string{"generate-go", "-in", badIn, "-out", uniOut, "-package", "unicli", "-lexical-only"}); err == nil {
		t.Fatal("expected error from generate-go on unknown Unicode class")
	}
	after, err := os.ReadFile(uniOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != uniText {
		t.Fatal("failed generate-go clobbered previous output file")
	}
}

func TestASCIIFoldCLI(t *testing.T) {
	dir := t.TempDir()
	src := `class Folded = ascii:[a-z]
pattern Tag = ascii:"</Tag>"
token Word = Folded+
token Close = Tag
`
	in := filepath.Join(dir, "ascii_fold.prosa")
	out := filepath.Join(dir, "ascii_fold_gen.go")
	if err := os.WriteFile(in, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check", "-in", in, "-lexical-only"}); err != nil {
		t.Fatalf("check -lexical-only with ascii: failed: %v", err)
	}
	if err := run([]string{"generate-go", "-in", in, "-out", out, "-package", "asciifoldcli", "-lexical-only"}); err != nil {
		t.Fatalf("generate-go -lexical-only with ascii: failed: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if strings.Contains(text, `"unicode"`) || strings.Contains(text, "core.LiteralIgnoreCase") || strings.Contains(text, "leafkit") {
		t.Fatalf("unexpected unicode/LiteralIgnoreCase/leafkit in ascii-fold output:\n%s", text)
	}
	if !strings.Contains(text, "func prosaASCIIFold(") || !strings.Contains(text, `core.RuneSet("Tt")`) {
		t.Fatalf("missing expected ASCII fold lowering in output:\n%s", text)
	}
}
