package scannerdfa_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
	"github.com/xiam/prosa/scannerdfa"
)

type oracleToken struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type oracleResult struct {
	Tokens []oracleToken `json:"tokens,omitempty"`
	Err    string        `json:"err,omitempty"`
}

func compileProsa(t *testing.T, src string) *f.Program {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "grammar.prosa")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	prog, err := f.Link(path, nil)
	if err != nil {
		t.Fatalf("fragments.Link: %v", err)
	}
	return prog
}

// runGogenOracle generates a Go lexer via gogen.Generate and runs it on every
// input in inputs, returning the exact Go/ByteScan token streams or errors.
func runGogenOracle(t *testing.T, prog *f.Program, inputs []string) []oracleResult {
	t.Helper()
	code, err := gogen.Generate(prog, gogen.Options{Package: "genlex"})
	if err != nil {
		t.Fatalf("gogen.Generate: %v", err)
	}
	dir := t.TempDir()
	mod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(strings.Replace(string(mod), "module github.com/xiam/prosa", "module fixture", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile("../go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lexer.go"), code, 0o600); err != nil {
		t.Fatal(err)
	}

	rawInputs := make([][]byte, len(inputs))
	for i, s := range inputs {
		rawInputs[i] = []byte(s)
	}
	inJSON, err := json.Marshal(rawInputs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inputs.json"), inJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "results.json")

	driver := `package genlex

import (
	"encoding/json"
	"os"
	"testing"
)

type oracleToken struct {
	Kind  string ` + "`json:\"kind\"`" + `
	Text  string ` + "`json:\"text\"`" + `
	Start int    ` + "`json:\"start\"`" + `
	End   int    ` + "`json:\"end\"`" + `
}

type oracleResult struct {
	Tokens []oracleToken ` + "`json:\"tokens,omitempty\"`" + `
	Err    string        ` + "`json:\"err,omitempty\"`" + `
}

func TestOracleDriver(t *testing.T) {
	raw, err := os.ReadFile("inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	var inputs [][]byte
	if err := json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	results := make([]oracleResult, len(inputs))
	for i, in := range inputs {
		toks, err := Tokens("input.src", string(in))
		if err != nil {
			results[i] = oracleResult{Err: err.Error()}
			continue
		}
		out := make([]oracleToken, len(toks))
		for j, tok := range toks {
			out[j] = oracleToken{
				Kind:  string(tok.Kind),
				Text:  tok.Text,
				Start: tok.Span.Start,
				End:   tok.Span.End,
			}
		}
		results[i] = oracleResult{Tokens: out}
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("results.json", encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "driver_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-mod=readonly", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gogen oracle failed: %v\n%s", err, out)
	}

	rawOut, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var results []oracleResult
	if err := json.Unmarshal(rawOut, &results); err != nil {
		t.Fatal(err)
	}
	return results
}

func assertParityWithGogen(t *testing.T, grammar string, inputs []string) {
	t.Helper()
	prog := compileProsa(t, grammar)
	tbl, err := scannerdfa.CompileProgram(prog, scannerdfa.Options{})
	if err != nil {
		t.Fatalf("CompileProgram: %v", err)
	}
	oracle := runGogenOracle(t, prog, inputs)
	for i, in := range inputs {
		gotTokens, _, gotErr := tbl.Tokenize("input.src", in)
		want := oracle[i]
		if want.Err != "" {
			if gotErr == nil {
				t.Errorf("input[%d] %q: expected error %q, got tokens %+v", i, in, want.Err, gotTokens)
				continue
			}
			if gotErr.Error() != want.Err {
				t.Errorf("input[%d] %q: error mismatch:\n  got:  %q\n  want: %q", i, in, gotErr.Error(), want.Err)
			}
			continue
		}
		if gotErr != nil {
			t.Errorf("input[%d] %q: unexpected error: %v (want %+v)", i, in, gotErr, want.Tokens)
			continue
		}
		if len(gotTokens) != len(want.Tokens) {
			t.Errorf("input[%d] %q: token count mismatch: got %d (%+v), want %d (%+v)", i, in, len(gotTokens), gotTokens, len(want.Tokens), want.Tokens)
			continue
		}
		for j, wt := range want.Tokens {
			gt := gotTokens[j]
			if gt.Kind != wt.Kind || gt.Text != wt.Text || gt.Span.Start != wt.Start || gt.Span.End != wt.End {
				t.Errorf("input[%d] %q token[%d]:\n  got:  kind=%q text=%q span=[%d,%d)\n  want: kind=%q text=%q span=[%d,%d)",
					i, in, j, gt.Kind, gt.Text, gt.Span.Start, gt.Span.End, wt.Kind, wt.Text, wt.Start, wt.End)
			}
		}
	}
}

func TestParityTokenAndSkipEqualLengthTies(t *testing.T) {
	// Case 1: token declared before skip -> token wins equal-length tie ("--"),
	// while longer skip ("---") wins by longest-match.
	tokenFirst := `language tie1
version 1.0.0

token Dash2 = "--"
skip DashRun = "-"+
skip WS = [ " " | "\t" ]+
token Word = [a-z]+

root File = (Dash2 | Word)*
`
	assertParityWithGogen(t, tokenFirst, []string{
		"a -- b",
		"a - b",
		"a --- b",
		"-- --- --",
	})

	// Case 2: skip declared before token -> skip wins equal-length tie ("--"),
	// while longer token ("---") wins by longest-match.
	skipFirst := `language tie2
version 1.0.0

skip Dash2 = "--"
token DashRun = "-"+
skip WS = [ " " | "\t" ]+
token Word = [a-z]+

root File = (DashRun | Word)*
`
	assertParityWithGogen(t, skipFirst, []string{
		"a -- b",
		"a - b",
		"a --- b",
		"-- --- --",
	})
}

func TestParityNamedMatcherVsInlineLiteralTies(t *testing.T) {
	// Named token Ident matches "let" and "return"; inline literals "let" and
	// "=>" appear in parser rules. Equal-length tie on "let" must go to named
	// token Ident (declared before inline literals), while "=>" has no named
	// matcher so it matches $literal1. Also verify skip declared before inline
	// literal wins equal-length tie on ";".
	grammar := `language lit_tie
version 1.0.0

skip SemiSkip = ";"
skip WS = [ " " | "\t" ]+
token Ident = [a-z]+

node Stmt = "let" Ident "=>" Ident ";"
root File = Stmt*
`
	assertParityWithGogen(t, grammar, []string{
		"let x => y;",
		"let a => b ;",
	})
}

func TestParityUnicodeClassesCaseFoldingAndByteSpans(t *testing.T) {
	grammar := `language uni_parity
version 1.0.0

class IdentStart = \p{L} | \p{Other_ID_Start} | "_"
class IdentCont = @IdentStart | \p{Nd} | \p{Mn} | \p{Mc} | \p{Pc}
class NotNewline = ^("\n" | "\r")
class FoldedAlpha = i[\p{Ll}]
class ASCIIFolded = ascii:[a-z]

skip WS = [\p{White_Space}]+
token FoldedKW = i"kelvin"
token ASCIIKW = ascii:"select"
token Ident = IdentStart IdentCont*
token Number = [\p{Nd}]+
token Hash = "#" NotNewline*

root File = (FoldedKW | ASCIIKW | Ident | Number | Hash)*
`
	// Include:
	// - ASCII, 2-byte UTF-8 (Latin café, Greek αβγ), 3-byte UTF-8 (CJK 漢字, Kelvin sign U+212A 'K'), 4-byte UTF-8 (emoji 🚀 in comment)
	// - Unicode SimpleFold: 'K' (U+212A Kelvin sign) folds with 'k'/'K' in i"kelvin"
	// - ASCIIFold: "SELECT" / "SeLeCt" match a"select", while non-ASCII 'ſ' (U+017F long s) does NOT fold in a"select"
	assertParityWithGogen(t, grammar, []string{
		"kelvin KELVIN \u212aelvin",
		"select SELECT SeLeCt",
		"\u017felect",
		"caf\u00e9 \u03b1\u03b2\u03b3 \u6f22\u5b57 123 \u0661\u0662\u0663",
		"id_1 # comment \U0001f680 end\nid_2",
		"\u00a0\u2003hello\u3000world",
	})
}

func TestParityMalformedUTF8Rejection(t *testing.T) {
	grammar := `language utf8_check
version 1.0.0

skip WS = [ " " ]+
token Word = [a-z]+

root File = Word*
`
	badInputs := []string{
		string([]byte{0xff}),
		"abc " + string([]byte{0x80}) + " def",
		"hello " + string([]byte{0xc3}),             // truncated 2-byte sequence
		"hello " + string([]byte{0xe2, 0x82}),       // truncated 3-byte sequence
		"hello " + string([]byte{0xed, 0xa0, 0x80}), // UTF-16 surrogate U+D800
		"hello " + string([]byte{0xc0, 0xaf}),       // overlong '/'
	}
	assertParityWithGogen(t, grammar, badInputs)

	// Also verify the exact ScanError kind and byte span offset.
	prog := compileProsa(t, grammar)
	tbl, err := scannerdfa.CompileProgram(prog, scannerdfa.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, span, err := tbl.Tokenize("bad.src", "abc "+string([]byte{0x80})+" def")
	if err == nil {
		t.Fatal("expected invalid UTF-8 error")
	}
	var scanErr *scannerdfa.ScanError
	if !errors.As(err, &scanErr) {
		t.Fatalf("expected *scannerdfa.ScanError, got %T: %v", err, err)
	}
	if scanErr.Kind != scannerdfa.ScanInvalidUTF8 {
		t.Fatalf("got ScanError.Kind %q, want %q", scanErr.Kind, scannerdfa.ScanInvalidUTF8)
	}
	if span == nil || span.Start != 4 || span.End != 5 {
		t.Fatalf("got invalid UTF-8 span %+v, want [4,5)", span)
	}
}

func TestParityExactRepetitionAndPatterns(t *testing.T) {
	grammar := `language exact_rep
version 1.0.0

pattern Hex = [0-9] | [a-f] | [A-F]
skip WS = [ " " | "\n" ]+
token DeadZero = [a-z]{0} "ok"
token Hex4 = Hex{4}
token Word = [a-z]+

root File = (DeadZero | Hex4 | Word)*
`
	assertParityWithGogen(t, grammar, []string{
		"ok dead beef 00FF word",
		"ok1234 abcd",
	})
}

func TestConstructionLimitsDiagnosableRefusal(t *testing.T) {
	grammar := `language limit_test
version 1.0.0

class StrChar = ^("\"" | "\n")
token Ident = [a-z]+
token Number = [0-9]+
token Str = "\"" StrChar* "\""

root File = (Ident | Number | Str)*
`
	prog := compileProsa(t, grammar)

	cases := []struct {
		name     string
		opts     scannerdfa.Options
		wantKind scannerdfa.LimitKind
	}{
		{
			name:     "nfa-states",
			opts:     scannerdfa.Options{MaxNFAStates: 5},
			wantKind: scannerdfa.LimitNFAStates,
		},
		{
			name:     "dfa-states",
			opts:     scannerdfa.Options{MaxDFAStates: 3},
			wantKind: scannerdfa.LimitDFAStates,
		},
		{
			name:     "dfa-transitions",
			opts:     scannerdfa.Options{MaxTransitions: 8},
			wantKind: scannerdfa.LimitTransitions,
		},
		{
			name:     "dfa-table-bytes",
			opts:     scannerdfa.Options{MaxTableBytes: 280},
			wantKind: scannerdfa.LimitTableBytes,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := scannerdfa.CompileProgram(prog, tc.opts)
			if err == nil {
				t.Fatalf("expected %s limit error, got nil", tc.wantKind)
			}
			var limErr *scannerdfa.LimitError
			if !errors.As(err, &limErr) {
				t.Fatalf("expected *scannerdfa.LimitError, got %T: %v", err, err)
			}
			if limErr.Kind != tc.wantKind {
				t.Errorf("got LimitError.Kind %q, want %q", limErr.Kind, tc.wantKind)
			}
			if limErr.Actual <= limErr.Limit {
				t.Errorf("expected Actual (%d) > Limit (%d)", limErr.Actual, limErr.Limit)
			}
			if limErr.File == "" {
				t.Errorf("expected source-located File in LimitError, got empty: %v", limErr)
			}
			if limErr.Declaration == "" {
				t.Errorf("expected Declaration in LimitError, got empty: %v", limErr)
			}
		})
	}

	// Negative limits are rejected cleanly.
	if _, err := scannerdfa.CompileProgram(prog, scannerdfa.Options{MaxDFAStates: -1}); err == nil {
		t.Fatal("expected error for negative MaxDFAStates")
	}
}

func TestRejectCyclicPatternAndClassDeclarations(t *testing.T) {
	cases := []struct {
		name    string
		grammar string
	}{
		{
			name: "pattern-cycle",
			grammar: `language pat_cycle
version 1.0.0

pattern A = B
pattern B = A
token T = A

root Entry = T
`,
		},
		{
			name: "class-cycle",
			grammar: `language cls_cycle
version 1.0.0

class A = @B
class B = @A
token T = A

root Entry = T
`,
		},
		{
			name: "zero-repeat-pattern-cycle",
			grammar: `language Probe
version 1.0.0

pattern Loop = Loop{0}
token T = Loop "a"

root Entry = T
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prog := compileProsa(t, tc.grammar)
			_, err := scannerdfa.CompileProgram(prog, scannerdfa.Options{})
			if err == nil {
				t.Fatalf("expected cyclic declaration error, got nil")
			}
			var compErr *scannerdfa.CompileError
			if !errors.As(err, &compErr) {
				t.Fatalf("expected *scannerdfa.CompileError, got %T: %v", err, err)
			}
			if compErr.Kind != scannerdfa.CompileCycle {
				t.Errorf("got CompileError.Kind %q, want %q", compErr.Kind, scannerdfa.CompileCycle)
			}
			if compErr.File == "" {
				t.Errorf("expected source-located File in CompileError, got empty: %v", compErr)
			}
			if compErr.Declaration == "" {
				t.Errorf("expected Declaration in CompileError, got empty: %v", compErr)
			}
		})
	}

	// Non-recursive zero-repeat operand still compiles and consumes no input.
	nonRecursiveZero := `language nonrec_zero
version 1.0.0

pattern Word = [a-z]+
token T = Word{0} "a"

root Entry = T
`
	assertParityWithGogen(t, nonRecursiveZero, []string{
		"a",
		"ba",
	})

	// Shared acyclic diamond DAG (25 levels) under {0} validates in linear time.
	var diamond strings.Builder
	diamond.WriteString("language zero_diamond\nversion 1.0.0\n\n")
	diamond.WriteString("pattern P0 = \"x\"\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&diamond, "pattern P%d = P%d P%d\n", i, i-1, i-1)
	}
	diamond.WriteString("token T = P25{0} \"ok\"\n\nroot Entry = T\n")
	diamondProg := compileProsa(t, diamond.String())
	tbl, err := scannerdfa.CompileProgram(diamondProg, scannerdfa.Options{})
	if err != nil {
		t.Fatalf("expected acyclic zero-repeat diamond to compile, got: %v", err)
	}
	toks, _, err := tbl.Tokenize("diamond.src", "ok")
	if err != nil || len(toks) != 1 || toks[0].Text != "ok" {
		t.Fatalf("unexpected tokenization for zero-repeat diamond: toks=%+v err=%v", toks, err)
	}

	// Diamond DAG with a back edge below {0} is still rejected with CompileCycle.
	var cyclicDiamond strings.Builder
	cyclicDiamond.WriteString("language zero_diamond_cycle\nversion 1.0.0\n\n")
	cyclicDiamond.WriteString("pattern P0 = P25\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&cyclicDiamond, "pattern P%d = P%d P%d\n", i, i-1, i-1)
	}
	cyclicDiamond.WriteString("token T = P25{0} \"ok\"\n\nroot Entry = T\n")
	cyclicProg := compileProsa(t, cyclicDiamond.String())
	_, err = scannerdfa.CompileProgram(cyclicProg, scannerdfa.Options{})
	var compErr *scannerdfa.CompileError
	if !errors.As(err, &compErr) || compErr.Kind != scannerdfa.CompileCycle {
		t.Fatalf("expected CompileCycle for cyclic diamond under {0}, got: %v", err)
	}
}

func TestRejectNullableTokenAndSkipDeclarations(t *testing.T) {
	cases := []struct {
		name    string
		grammar string
	}{
		{
			name: "nullable-token",
			grammar: `language null_tok
version 1.0.0

token Maybe = "a"?

root Entry = Maybe
`,
		},
		{
			name: "nullable-skip",
			grammar: `language null_skip
version 1.0.0

skip OptWS = [ " " ]*
token Word = [a-z]+

root Entry = Word
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prog := compileProsa(t, tc.grammar)
			_, err := scannerdfa.CompileProgram(prog, scannerdfa.Options{})
			if err == nil {
				t.Fatalf("expected nullable matcher error, got nil")
			}
			var compErr *scannerdfa.CompileError
			if !errors.As(err, &compErr) {
				t.Fatalf("expected *scannerdfa.CompileError, got %T: %v", err, err)
			}
			if compErr.Kind != scannerdfa.CompileNullable {
				t.Errorf("got CompileError.Kind %q, want %q", compErr.Kind, scannerdfa.CompileNullable)
			}
			if compErr.File == "" {
				t.Errorf("expected source-located File in CompileError, got empty: %v", compErr)
			}
			if compErr.Declaration == "" {
				t.Errorf("expected Declaration in CompileError, got empty: %v", compErr)
			}
		})
	}

	// Nullable subexpressions inside a consuming rule remain supported.
	consuming := `language nullable_subexpr
version 1.0.0

skip WS = [ " " ]+
token Prefixed = "a"? "b"
token Starred = "x"* "y"

root Entry = (Prefixed | Starred)*
`
	assertParityWithGogen(t, consuming, []string{
		"b ab y xy xxxy",
	})
}

func TestParityMatcherlessGrammar(t *testing.T) {
	grammar := `language Probe
version 1.0.0

root Entry = Entry{0}
`
	assertParityWithGogen(t, grammar, []string{
		"",
		"abc",
	})
}
