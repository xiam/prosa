package fragments

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestASCIIFoldParsingAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "base.prosa", `class Lower = a-z | "é"
`)
	entry := put(t, dir, "main.prosa", `import "base"
class FoldedRange = ascii:[a-z]
class FoldedScalar = ascii:"k"
class FoldedRef = {
    ascii:[@base.Lower]
}
class OuterComp = ^ascii:[a-z]
class InnerComp = ascii:[^a]
pattern FoldedLit = ascii:"ab-é"
pattern FoldedEmpty = ascii:""
token FoldedTok = ascii:"key" ascii:[0-9 | a-f]+
`)
	prog, err := Compile(entry, Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	asciiFoldCount := 0
	var walk func(*Expr)
	walk = func(e *Expr) {
		if e.Kind == ASCIIFold {
			asciiFoldCount++
			if e.Span.Source == "" || e.Span.End <= e.Span.Start {
				t.Errorf("invalid span for ASCIIFold: %+v", e.Span)
			}
			if len(e.Children) != 1 {
				t.Errorf("expected 1 child for ASCIIFold, got %d", len(e.Children))
			}
		}
		for _, c := range e.Children {
			walk(c)
		}
	}
	for _, d := range prog.ValidationDeclarations {
		walk(d.Expression)
	}
	if asciiFoldCount != 9 {
		t.Fatalf("expected 9 ASCIIFold nodes, got %d", asciiFoldCount)
	}

	// Flattened Source() must preserve ascii: syntax and round-trip cleanly.
	flatSrc := prog.Source()
	for _, want := range []string{`ascii:[a-z]`, `ascii:"k"`, `ascii:[@Lower]`, `^ascii:[a-z]`, `ascii:[^a]`, `ascii:"ab-é"`, `ascii:""`, `ascii:"key"`} {
		if !strings.Contains(flatSrc, want) {
			t.Fatalf("flattened source missing %q:\n%s", want, flatSrc)
		}
	}
	flatPath := filepath.Join(dir, "flat.prosa")
	if err := os.WriteFile(flatPath, []byte(flatSrc), 0600); err != nil {
		t.Fatal(err)
	}
	prog2, err := Compile(flatPath, Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("round-trip Compile failed: %v", err)
	}
	if prog2.Source() != flatSrc {
		t.Fatalf("round-trip mismatch:\ngot:\n%s\nwant:\n%s", prog2.Source(), flatSrc)
	}
}

func TestASCIIFoldPreservesExistingIdentifiers(t *testing.T) {
	dir := t.TempDir()
	entry := put(t, dir, "compat.prosa", `language Compat
pattern a = "q"
pattern ascii = "r"
token T1 = a"x"
token T2 = a[x]
token T3 = ascii"y"
token T4 = ascii[y]
token T5 = ascii:"z"
root Main = T1 | T2 | T3 | T4 | T5
`)
	prog, err := Link(entry, nil)
	if err != nil {
		t.Fatalf("existing identifier boundary broke: %v", err)
	}
	for _, name := range []string{"T1", "T2", "T3", "T4"} {
		d, ok := prog.Lookup(Identity{File: entry, Name: name})
		if !ok {
			t.Fatalf("missing declaration %s", name)
		}
		if findExpr(d.Expression, ASCIIFold) != nil {
			t.Fatalf("%s unexpectedly parsed as ASCIIFold: %+v", name, d.Expression)
		}
	}
	t5, ok := prog.Lookup(Identity{File: entry, Name: "T5"})
	if !ok || findExpr(t5.Expression, ASCIIFold) == nil {
		t.Fatalf("T5 did not parse as ASCIIFold")
	}
}

func TestASCIIFoldDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{"space-after-prefix", "token T = ascii: \"x\"\n", "ascii: prefix must immediately precede a string or class"},
		{"prefix-before-unicode-class", "class C = ascii:\\p{L}\n", "ascii: prefix must immediately precede a string or class"},
		{"prefix-before-bare", "class C = ascii:a\n", "ascii: prefix must immediately precede a string or class"},
		{"prefix-at-eof", "token T = ascii:", "ascii: prefix must immediately precede a string or class"},
		{"qualified-ascii-fold", "language Test\nimport \"lib\"\ntoken T = lib.ascii:\"x\"\nroot Main = T\n", "expected declaration or nonempty expression"},
		{"range-endpoint", "class C = ascii:\"a\"-\"z\"\n", "expected declaration or nonempty expression"},
		{"multi-scalar-class-literal", "class C = ascii:\"ab\"\n", "expected one scalar in folded class literal"},
		{"empty-class-literal", "class C = ascii:\"\"\n", "expected one scalar in folded class literal"},
		{"node-ascii-fold", "language Test\nroot Main = ascii:\"x\"\n", "expected declaration or nonempty expression"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, "lib.prosa", `pattern ascii = "q"`)
			path := put(t, dir, "bad.prosa", tc.src)
			var err error
			if strings.Contains(tc.src, "language ") {
				_, err = Link(path, nil)
			} else {
				_, err = Compile(path, Options{LexicalOnly: true})
			}
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			var diag *Diagnostic
			if !errors.As(err, &diag) {
				t.Fatalf("expected *Diagnostic, got %T: %v", err, err)
			}
			if !strings.Contains(diag.Message, tc.wantSub) {
				t.Fatalf("got diagnostic %q, want substring %q", diag.Message, tc.wantSub)
			}
		})
	}
}
