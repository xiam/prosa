package fragments

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func TestUnicodeTableMatchesStdlib(t *testing.T) {
	for name, got := range unicodeTables {
		want, ok := unicode.Categories[name]
		if !ok {
			want, ok = unicode.Properties[name]
		}
		if !ok || got != want {
			t.Errorf("unicodeTables[%q] = %v, want stdlib table %v (found=%v)", name, got, want, ok)
		}
		if resolved, ok := UnicodeTable(name); !ok || resolved != got {
			t.Errorf("UnicodeTable(%q) = (%v, %v), want (%v, true)", name, resolved, ok, got)
		}
	}
	documented := []string{
		// General Categories (36)
		"C", "Cc", "Cf", "Co", "Cs",
		"L", "Ll", "Lm", "Lo", "Lt", "Lu",
		"M", "Mc", "Me", "Mn",
		"N", "Nd", "Nl", "No",
		"P", "Pc", "Pd", "Pe", "Pf", "Pi", "Po", "Ps",
		"S", "Sc", "Sk", "Sm", "So",
		"Z", "Zl", "Zp", "Zs",
		// Binary Properties (35)
		"ASCII_Hex_Digit", "Bidi_Control", "Dash", "Deprecated", "Diacritic",
		"Extender", "Hex_Digit", "Hyphen", "IDS_Binary_Operator",
		"IDS_Trinary_Operator", "Ideographic", "Join_Control",
		"Logical_Order_Exception", "Noncharacter_Code_Point",
		"Other_Alphabetic", "Other_Default_Ignorable_Code_Point",
		"Other_Grapheme_Extend", "Other_ID_Continue", "Other_ID_Start",
		"Other_Lowercase", "Other_Math", "Other_Uppercase",
		"Pattern_Syntax", "Pattern_White_Space",
		"Prepended_Concatenation_Mark", "Quotation_Mark", "Radical",
		"Regional_Indicator", "STerm", "Sentence_Terminal", "Soft_Dotted",
		"Terminal_Punctuation", "Unified_Ideograph", "Variation_Selector",
		"White_Space",
	}
	if len(unicodeTables) != len(documented) {
		t.Errorf("unicodeTables has %d entries, want %d documented entries", len(unicodeTables), len(documented))
	}
	for _, name := range documented {
		got, ok := UnicodeTable(name)
		if !ok {
			t.Errorf("UnicodeTable(%q) missing documented table", name)
			continue
		}
		want, inCat := unicode.Categories[name]
		if !inCat {
			want = unicode.Properties[name]
		}
		if got != want {
			t.Errorf("UnicodeTable(%q) = %v, want stdlib table %v", name, got, want)
		}
	}
	for _, bad := range []string{"", "l", "nd", "other_id_start", "Letter", "Digit", "Unknown"} {
		if _, ok := UnicodeTable(bad); ok {
			t.Errorf("UnicodeTable(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestUnicodeClassParsingCompositionAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "unicode.prosa")
	src := `class IdentStart = {
    \p{L} | \p{Nl} | \p{Other_ID_Start} | "_"
}
class IdentCont = @IdentStart | \p{Nd} | \p{Mn} | \p{Mc} | \p{Pc} | \p{Other_ID_Continue}
class NotSyntax = ^(\p{Pattern_Syntax} | \p{Pattern_White_Space})
class Folded = i[\p{Ll}]
pattern InlineUni = [\p{L} | \p{Nd}]+
token Ident = IdentStart IdentCont*
`
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := Compile(path, Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	seen := map[string]bool{}
	var walk func(*Expr)
	walk = func(e *Expr) {
		if e.Kind == UnicodeClass {
			seen[e.Text] = true
			if e.Span.Source == "" || e.Span.End <= e.Span.Start {
				t.Errorf("invalid span for UnicodeClass %q: %+v", e.Text, e.Span)
			}
		}
		for _, c := range e.Children {
			walk(c)
		}
	}
	for _, d := range prog.ValidationDeclarations {
		walk(d.Expression)
	}
	for _, want := range []string{"L", "Nl", "Other_ID_Start", "Nd", "Mn", "Mc", "Pc", "Other_ID_Continue", "Pattern_Syntax", "Pattern_White_Space", "Ll"} {
		if !seen[want] {
			t.Errorf("missing UnicodeClass %q in compiled IR (seen=%v)", want, seen)
		}
	}

	// Verify flattened Source() round-trips cleanly.
	flatPath := filepath.Join(dir, "flat.prosa")
	flatSrc := prog.Source()
	if !strings.Contains(flatSrc, `\p{Other_ID_Start}`) || !strings.Contains(flatSrc, `\p{Pattern_Syntax}`) {
		t.Fatalf("flattened source lost Unicode class syntax:\n%s", flatSrc)
	}
	if err := os.WriteFile(flatPath, []byte(flatSrc), 0600); err != nil {
		t.Fatal(err)
	}
	roundTrip, err := Compile(flatPath, Options{LexicalOnly: true})
	if err != nil {
		t.Fatalf("round-trip Compile failed: %v\nsource:\n%s", err, flatSrc)
	}
	if roundTrip.Source() != flatSrc {
		t.Fatalf("round-trip Source() mismatch:\ngot:\n%s\nwant:\n%s", roundTrip.Source(), flatSrc)
	}
}

func TestUnicodeClassDiagnostics(t *testing.T) {
	dir := t.TempDir()

	// Unknown / wrong-case / malformed Unicode classes produce defining-file diagnostics.
	cases := []struct {
		name    string
		src     string
		line    int
		wantSub string
	}{
		{"unknown-name", "class C = \\p{NotACategory}\n", 1, `unknown Unicode class "NotACategory"`},
		{"wrong-case", "\nclass C = \\p{l}\n", 2, `unknown Unicode class "l"`},
		{"go-alias-rejected", "class C = \\p{Letter}\n", 1, `unknown Unicode class "Letter"`},
		{"empty-braces", "class C = \\p{}\n", 1, "invalid or unterminated Unicode class"},
		{"unterminated", "\nclass C = \\p{L\n", 2, "invalid or unterminated Unicode class"},
		{"digit-start", "class C = \\p{1L}\n", 1, "invalid or unterminated Unicode class"},
		{"bare-backslash-p", "class C = \\p\n", 1, "invalid or unterminated Unicode class"},
		{"hyphen-in-name", "class C = \\p{L-M}\n", 1, "invalid or unterminated Unicode class"},
		{"range-left-endpoint", "class C = \\p{L}-z\n", 1, "expected declaration or nonempty expression"},
		{"range-right-endpoint", "class C = a-\\p{L}\n", 1, "expected declaration or nonempty expression"},
		{"outside-class-expr", "token T = \\p{L}\n", 1, "expected declaration or nonempty expression"},
		{"direct-fold", "class C = i\\p{L}\n", 1, "expected declaration or nonempty expression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".prosa")
			if err := os.WriteFile(p, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Compile(p, Options{LexicalOnly: true})
			var diag *Diagnostic
			if !errors.As(err, &diag) {
				t.Fatalf("%s: expected *Diagnostic, got %v", tc.name, err)
			}
			if diag.Line != tc.line {
				t.Errorf("%s: got line %d, want %d (%v)", tc.name, diag.Line, tc.line, diag)
			}
			if !strings.Contains(diag.Message, tc.wantSub) {
				t.Errorf("%s: got message %q, want substring %q", tc.name, diag.Message, tc.wantSub)
			}
		})
	}

	// Imported file diagnostic retains defining file and physical line.
	impPath := filepath.Join(dir, "bad_uni.prosa")
	entryPath := filepath.Join(dir, "entry.prosa")
	if err := os.WriteFile(impPath, []byte("class Good = \\p{L}\nclass Bad = \\p{Bogus}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entryPath, []byte("import \"./bad_uni.prosa\"\ntoken T = [a-z]+\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Compile(entryPath, Options{LexicalOnly: true})
	var diag *Diagnostic
	if !errors.As(err, &diag) {
		t.Fatalf("expected *Diagnostic for imported unknown Unicode class, got %v", err)
	}
	if !strings.HasSuffix(string(diag.Span.Source), "bad_uni.prosa") || diag.Line != 2 {
		t.Fatalf("expected diagnostic in bad_uni.prosa:2, got %s:%d (%v)", diag.Span.Source, diag.Line, diag)
	}
}
