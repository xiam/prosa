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
