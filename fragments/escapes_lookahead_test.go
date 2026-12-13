package fragments

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestScalarEscapesHexAndUnicode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "escapes.prosa")
	src := `class Control = "\x00"-"\x1f" | "\x7f"
class High = "\x80" | "\xff" | "\u017f" | "\u2028"
token Word = "\x41\u0042"
`
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := Compile(path, Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if len(prog.ValidationDeclarations) != 3 {
		t.Fatalf("got %d declarations, want 3", len(prog.ValidationDeclarations))
	}
	// Verify "\x80" decoded to U+0080 (valid UTF-8) and "\x41\u0042" decoded to "AB".
	firstLeaf := func(e *Expr) *Expr {
		for len(e.Children) > 0 && e.Kind != Literal && e.Kind != Scalar {
			e = e.Children[0]
		}
		return e
	}
	for _, d := range prog.ValidationDeclarations {
		switch d.Name {
		case "High":
			got := firstLeaf(d.Expression).Text
			if !utf8.ValidString(got) || got != string(rune(0x80)) {
				t.Fatalf("High[0] = %q, want U+0080", got)
			}
		case "Word":
			got := firstLeaf(d.Expression).Text
			if got != "AB" {
				t.Fatalf("Word = %q, want %q", got, "AB")
			}
		}
	}
}

func TestScalarEscapesRejectMalformedAndSurrogates(t *testing.T) {
	cases := []struct {
		name string
		src  string
		line int
	}{
		{"truncated-hex", "token A = \"\\x1\"\n", 1},
		{"non-hex-x", "token A = \"\\xZZ\"\n", 1},
		{"truncated-unicode", "token A = \"\\u123\"\n", 1},
		{"non-hex-u", "token A = \"\\u123G\"\n", 1},
		{"low-surrogate", "class C = \"\\uD800\"\n", 1},
		{"high-surrogate", "\nclass C = \"\\uDFFF\"\n", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Read("bad.prosa", tc.src)
			var diag *Diagnostic
			if !errors.As(err, &diag) {
				t.Fatalf("expected *Diagnostic for %s, got %v", tc.name, err)
			}
			if diag.Line != tc.line {
				t.Fatalf("%s: got line %d, want %d (%v)", tc.name, diag.Line, tc.line, diag)
			}
		})
	}
}

func TestLookaheadParsingAndValidation(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.prosa")
	goodSrc := `language LA
token Ident = [a-z]+
token Semi = ";"
node Item = Ident !Semi
node Guarded = &Ident Ident !("." | "(" | "[")
root File = (Item | Guarded)
`
	if err := os.WriteFile(good, []byte(goodSrc), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := Compile(good, Options{})
	if err != nil {
		t.Fatalf("Compile good lookahead failed: %v", err)
	}
	foundPos, foundNeg := false, false
	var walk func(*Expr)
	walk = func(e *Expr) {
		if e.Kind == LookaheadPos {
			foundPos = true
		}
		if e.Kind == LookaheadNeg {
			foundNeg = true
		}
		for _, c := range e.Children {
			walk(c)
		}
	}
	for _, d := range prog.ValidationDeclarations {
		walk(d.Expression)
	}
	if !foundPos || !foundNeg {
		t.Fatalf("expected both LookaheadPos and LookaheadNeg, got pos=%v neg=%v", foundPos, foundNeg)
	}

	badCases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{"node-operand", "language B\ntoken T = \"a\"\nnode N = T\nroot R = &N T\n", "must be a token or literal"},
		{"multi-token-seq", "language B\ntoken T = \"a\"\nroot R = &(T \"b\") T\n", "multi-token sequence"},
		{"capture-on-lookahead", "language B\ntoken T = \"a\"\nroot R = &T->x T\n", "cannot take a quantifier or capture"},
		{"quantifier-on-lookahead", "language B\ntoken T = \"a\"\nroot R = !T* T\n", "cannot take a quantifier or capture"},
		{"nested-lookahead", "language B\ntoken T = \"a\"\nroot R = &(&T) T\n", "unsupported"},
		{"empty-literal-lookahead", "language B\ntoken T = \"a\"\nroot R = &\"\" T\n", "empty node literal"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".prosa")
			if err := os.WriteFile(p, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Compile(p, Options{})
			var diag *Diagnostic
			if !errors.As(err, &diag) || !strings.Contains(diag.Message, tc.wantSub) {
				t.Fatalf("%s: expected Diagnostic containing %q, got %v", tc.name, tc.wantSub, err)
			}
		})
	}
}
