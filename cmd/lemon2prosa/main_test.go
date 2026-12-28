package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/gogen"
	"github.com/xiam/prosa/lemonimport"
)

func TestCLILemonFlagsDefinesEntryAndDeterminism(t *testing.T) {
	dir := t.TempDir()
	lemonSrc := `
%token_type {int}
%realloc grow_stack
%free "release_stack"
%start_symbol entry
%left LINK.

%ifdef ENABLE_BETA
%token BETA.
%token_class active BETA | GAMMA.
%endif

unused_first ::= ALPHA.
entry ::= list.
entry ::= FORM expression.
entry ::= GROUP nested CLOSE.
expression ::= expression link expression. [LINK]
expression ::= VALUE.
link ::= LINK.
link ::= LINK MODIFIER.
nested ::= nested OPEN nested CLOSE.
nested ::= .
list ::= list COMMA item(elem_alias). { /* action */ }
list ::= item.
%ifdef ENABLE_BETA
item ::= active.
%else
item ::= ALPHA.
%endif
bad_recovery ::= OPEN error CLOSE.
`
	inPath := filepath.Join(dir, "sample.y")
	if err := os.WriteFile(inPath, []byte(lemonSrc), 0644); err != nil {
		t.Fatal(err)
	}
	inSHA := lemonimport.SHA256Hex([]byte(lemonSrc))

	manifestJSON := `{
  "excludeRules": ["bad_recovery"]
}`
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0644); err != nil {
		t.Fatal(err)
	}

	out1 := filepath.Join(dir, "out1.prosa")
	bind1 := filepath.Join(dir, "bind1.json")
	rep1 := filepath.Join(dir, "rep1.json")
	var stdout bytes.Buffer
	if err := run([]string{
		"-in", inPath,
		"-D", "ENABLE_BETA",
		"-verify-sha256", inSHA,
		"-select-manifest", manifestPath,
		"-out", out1,
		"-bindings-out", bind1,
		"-report-out", rep1,
		"-report-detail", "full",
	}, &stdout); err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}

	out2 := filepath.Join(dir, "out2.prosa")
	bind2 := filepath.Join(dir, "bind2.json")
	rep2 := filepath.Join(dir, "rep2.json")
	if err := run([]string{
		"-in", inPath,
		"-D", "ENABLE_BETA",
		"-verify-sha256", inSHA,
		"-select-manifest", manifestPath,
		"-out", out2,
		"-bindings-out", bind2,
		"-report-out", rep2,
		"-report-detail", "full",
	}, &stdout); err != nil {
		t.Fatalf("run 2 failed: %v", err)
	}

	p1, _ := os.ReadFile(out1)
	p2, _ := os.ReadFile(out2)
	if !bytes.Equal(p1, p2) {
		t.Fatal("non-deterministic .prosa output across repeated runs")
	}
	b1, _ := os.ReadFile(bind1)
	b2, _ := os.ReadFile(bind2)
	if !bytes.Equal(b1, b2) {
		t.Fatal("non-deterministic -bindings-out output across repeated runs")
	}
	r1, _ := os.ReadFile(rep1)
	r2, _ := os.ReadFile(rep2)
	if !bytes.Equal(r1, r2) {
		t.Fatal("non-deterministic -report-out output across repeated runs")
	}

	bindings, err := gogen.ReadBindings(bytes.NewReader(b1))
	if err != nil {
		t.Fatalf("gogen.ReadBindings failed: %v\n%s", err, b1)
	}
	if _, ok := bindings.Operands["BETA"]; !ok {
		t.Fatalf("expected BETA operand when -D ENABLE_BETA passed, got %+v", bindings.Operands)
	}
	if _, ok := bindings.Operands["ALPHA"]; ok {
		t.Fatalf("expected ALPHA omitted when -D ENABLE_BETA enabled ifdef branch, got %+v", bindings.Operands)
	}

	var report lemonimport.Report
	if err := json.Unmarshal(r1, &report); err != nil {
		t.Fatal(err)
	}
	if !report.Compilable || report.EntrySource != "start_symbol" || report.StartSymbol != "entry" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(report.LoweredPrecRules) != 1 || report.LoweredPrecRules[0].Rule != "expression" ||
		!strings.Contains(string(p1), "node nested") {
		t.Fatalf("missing operator or nested-list lowering: %+v\n%s", report.LoweredPrecRules, p1)
	}
	if report.StrippedAliases != 1 || report.StrippedActions != 1 {
		t.Fatalf("expected 1 alias + 1 action stripped, got aliases=%d actions=%d", report.StrippedAliases, report.StrippedActions)
	}

	// Verify -roots override switches root cleanly.
	outRoot := filepath.Join(dir, "override.prosa")
	repRoot := filepath.Join(dir, "override_rep.json")
	if err := run([]string{
		"-in", inPath,
		"-select-manifest", manifestPath,
		"-roots", "unused_first",
		"-out", outRoot,
		"-report-out", repRoot,
	}, &stdout); err != nil {
		t.Fatalf("-roots override failed: %v", err)
	}
	rOvBytes, _ := os.ReadFile(repRoot)
	var repOv lemonimport.Report
	if err := json.Unmarshal(rOvBytes, &repOv); err != nil {
		t.Fatal(err)
	}
	if repOv.EntrySource != "roots-flag" || len(repOv.Roots) != 1 || repOv.Roots[0] != "unused_first" {
		t.Fatalf("expected roots-flag unused_first, got %+v", repOv)
	}
}

func TestCLIReduceConflictsUseSourceOrder(t *testing.T) {
	const common = `%left LOW.
%left HIGH.
start ::= high END.
start ::= first END.
start ::= second END.
start ::= A first X.
start ::= B second Y.
high ::= OTHER.
`
	const first = "first ::= ITEM. [LOW]"
	const second = "second ::= ITEM. [LOW]"
	const high = "high ::= ITEM. [HIGH]"

	for _, tc := range []struct {
		name, tail     string
		conflictLine   int
		conflictColumn int
	}{
		{name: "low-rules-first", tail: first + "\n" + second + "\n" + high, conflictLine: 10, conflictColumn: 1},
		{name: "high-rule-first", tail: high + "\n" + first + "\n" + second},
		{name: "low-rules-first-on-one-line", tail: first + " " + second + " " + high, conflictLine: 9, conflictColumn: len(first) + 2},
		{name: "high-rule-first-on-one-line", tail: high + " " + first + " " + second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			inPath := filepath.Join(dir, "ordered.y")
			if err := os.WriteFile(inPath, []byte(common+tc.tail+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			outPath := filepath.Join(dir, "ordered.prosa")
			var stdout bytes.Buffer
			err := run([]string{"-in", inPath, "-out", outPath}, &stdout)
			if tc.conflictLine != 0 {
				var sourceErr *lemonimport.SourceError
				want := lemonimport.Pos{File: inPath, Line: tc.conflictLine, Col: tc.conflictColumn}
				if !errors.As(err, &sourceErr) || sourceErr.Pos != want ||
					!strings.Contains(sourceErr.Msg, "unresolved Lemon reduce/reduce conflict on END between rules first and second") {
					t.Fatalf("expected a source-located conflict at %v, got %v", want, err)
				}
				if _, err := os.Stat(outPath); !os.IsNotExist(err) {
					t.Fatalf("expected no fragment on conflict, stat error = %v", err)
				}
				if stdout.Len() != 0 {
					t.Fatalf("expected no stdout on conflict, got %q", stdout.String())
				}
				return
			}

			if err != nil {
				t.Fatalf("expected higher precedence to resolve both lower reductions, got %v", err)
			}
			fragment, err := os.ReadFile(outPath)
			if err != nil || !bytes.Contains(fragment, []byte("node start")) {
				t.Fatalf("expected a start rule in written fragment, content = %q, error = %v", fragment, err)
			}
		})
	}
}

func TestCLIFailClosedNoOutputOnErrors(t *testing.T) {
	dir := t.TempDir()
	wildPath := filepath.Join(dir, "wild.y")
	if err := os.WriteFile(wildPath, []byte("start ::= A.\n%wildcard ANY.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "should_not_exist.prosa")
	var stdout bytes.Buffer
	err := run([]string{"-in", wildPath, "-out", outPath}, &stdout)
	if err == nil || !strings.Contains(err.Error(), ":2:1:") {
		t.Fatalf("expected line 2 col 1 SourceError, got %v", err)
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected no output file created on fail-closed error, statErr=%v", statErr)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected no stdout emitted on fail-closed error, got %q", stdout.String())
	}

	errSymPath := filepath.Join(dir, "errsym.y")
	if err := os.WriteFile(errSymPath, []byte("start ::= OPEN error CLOSE.\nstart ::= BAD.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run([]string{"-in", errSymPath, "-out", outPath}, &stdout); err == nil || !strings.Contains(err.Error(), ":1:16:") {
		t.Fatalf("expected error symbol location :1:16:, got %v", err)
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected no output file on error symbol, statErr=%v", statErr)
	}

	dotPath := filepath.Join(dir, "dot.y")
	if err := os.WriteFile(dotPath, []byte("%start_symbol entry.\nentry ::= A.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-in", dotPath}, &stdout); err == nil || !strings.Contains(err.Error(), ":1:20:") {
		t.Fatalf("expected dotted start_symbol SourceError at :1:20:, got %v", err)
	}

	// Same output file collision rejected cleanly.
	if err := run([]string{"-in", dotPath, "-out", outPath, "-report-out", outPath}, &stdout); err == nil || !strings.Contains(err.Error(), "same file") {
		t.Fatalf("expected same file error, got %v", err)
	}

	// Wrong verify SHA rejected.
	if err := run([]string{"-in", dotPath, "-verify-sha256", strings.Repeat("0", 64)}, &stdout); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch, got %v", err)
	}

	// Standalone -augment mode emits Prosa node rules cleanly.
	augJSON := `{"sourceName":"cats","ruleOrder":["kw_group"],"ruleTokens":{"kw_group":[{"token":"TOK_A","line":1},{"token":"TOK_B","line":2}]}}`
	augPath := filepath.Join(dir, "aug.json")
	if err := os.WriteFile(augPath, []byte(augJSON), 0644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run([]string{"-augment", augPath, "-augment-sha256", lemonimport.SHA256Hex([]byte(augJSON))}, &stdout); err != nil {
		t.Fatalf("standalone -augment failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "node kw_group = {") || !strings.Contains(stdout.String(), "TOK_A") {
		t.Fatalf("unexpected standalone -augment output:\n%s", stdout.String())
	}
}
