package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/gogen"
	"github.com/xiam/prosa/pegimport"
)

func TestCLIAllFlagsAndDeterminism(t *testing.T) {
	dir := t.TempDir()
	gramSrc := `# Synthetic neutral PEG grammar
@class SynthParser
start[root_ty] (memo):
    | a[list_ty*]=item_list NL
    | bad_cut
item_list:
    | ';'.item+ [';']
item:
    | 'kw' NAME
    | "soft" NAME
    | kw_cat
bad_cut:
    | 'x' ~ 'y'
`
	inPath := filepath.Join(dir, "synth.gram")
	if err := os.WriteFile(inPath, []byte(gramSrc), 0644); err != nil {
		t.Fatal(err)
	}
	inSHA := pegimport.SHA256Hex([]byte(gramSrc))

	manifestJSON := `{
  "roots": ["start"],
  "excludeRules": ["bad_cut"]
}
`
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0644); err != nil {
		t.Fatal(err)
	}

	augJSON := `{
  "sourceName": "synthetic-categories",
  "ruleOrder": ["kw_cat"],
  "ruleTokens": {
    "kw_cat": [
      {"token": "CAT_A", "line": 1},
      {"token": "CAT_B", "line": 2}
    ]
  }
}
`
	augPath := filepath.Join(dir, "augment.json")
	if err := os.WriteFile(augPath, []byte(augJSON), 0644); err != nil {
		t.Fatal(err)
	}
	augSHA := pegimport.SHA256Hex([]byte(augJSON))

	out1 := filepath.Join(dir, "out1.prosa")
	bind1 := filepath.Join(dir, "bind1.json")
	rep1 := filepath.Join(dir, "rep1.json")
	var stdout bytes.Buffer
	err := run([]string{
		"-in", inPath,
		"-out", out1,
		"-verify-sha256", inSHA,
		"-select-manifest", manifestPath,
		"-augment", augPath,
		"-augment-sha256", augSHA,
		"-bindings-out", bind1,
		"-report-out", rep1,
		"-report-detail", "full",
	}, &stdout)
	if err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}

	// Repeat run and verify byte-identical output.
	out2 := filepath.Join(dir, "out2.prosa")
	bind2 := filepath.Join(dir, "bind2.json")
	rep2 := filepath.Join(dir, "rep2.json")
	if err := run([]string{
		"-in", inPath,
		"-out", out2,
		"-verify-sha256", inSHA,
		"-select-manifest", manifestPath,
		"-augment", augPath,
		"-augment-sha256", augSHA,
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
		t.Fatal("non-deterministic -bindings-out JSON across repeated runs")
	}
	r1, _ := os.ReadFile(rep1)
	r2, _ := os.ReadFile(rep2)
	if !bytes.Equal(r1, r2) {
		t.Fatal("non-deterministic -report-out JSON across repeated runs")
	}

	// Verify default choice-policy is "first" with unboundedLookahead: true in bindings JSON.
	bindings, err := gogen.ReadBindings(bytes.NewReader(b1))
	if err != nil {
		t.Fatalf("gogen.ReadBindings failed on generated bindings: %v\n%s", err, b1)
	}
	if bindings.DefaultRules == nil || bindings.DefaultRules.ChoicePolicy != "first" || !bindings.DefaultRules.UnboundedLookahead {
		t.Fatalf("expected defaultRules {choicePolicy:first, unboundedLookahead:true}, got %+v", bindings.DefaultRules)
	}
	if _, ok := bindings.Operands["SQ_kw"]; !ok {
		t.Fatalf("missing SQ_kw operand in bindings: %+v", bindings.Operands)
	}
	if _, ok := bindings.Operands["DQ_soft"]; !ok {
		t.Fatalf("missing DQ_soft operand in bindings: %+v", bindings.Operands)
	}

	// Verify report JSON contains full manifest inventory and augmentation accounting.
	var report pegimport.Report
	if err := json.Unmarshal(r1, &report); err != nil {
		t.Fatal(err)
	}
	if !report.Compilable || report.ChoicePolicy != "first" || !report.UnboundedLookahead {
		t.Fatalf("unexpected report summary: %+v", report)
	}
	if len(report.RetainedRules) == 0 || len(report.ExcludedRules) != 1 || report.ExcludedRules[0].Rule != "bad_cut" {
		t.Fatalf("unexpected manifest inventory: retained=%+v excluded=%+v", report.RetainedRules, report.ExcludedRules)
	}
	if len(report.Augmentations) != 1 || report.Augmentations[0].AddedProductions != 1 || report.Augmentations[0].AddedAlternatives != 2 {
		t.Fatalf("unexpected augmentation report: %+v", report.Augmentations)
	}

	// Verify -choice-policy longest emits choicePolicy=longest without unboundedLookahead.
	bindLongest := filepath.Join(dir, "bind_longest.json")
	if err := run([]string{
		"-in", inPath,
		"-out", filepath.Join(dir, "out_longest.prosa"),
		"-select-manifest", manifestPath,
		"-augment", augPath,
		"-bindings-out", bindLongest,
		"-choice-policy", "longest",
		"-report-detail", "summary",
	}, &stdout); err != nil {
		t.Fatalf("longest run failed: %v", err)
	}
	bL, _ := os.ReadFile(bindLongest)
	bindingsL, err := gogen.ReadBindings(bytes.NewReader(bL))
	if err != nil {
		t.Fatal(err)
	}
	if bindingsL.DefaultRules == nil || bindingsL.DefaultRules.ChoicePolicy != "longest" || bindingsL.DefaultRules.UnboundedLookahead {
		t.Fatalf("expected longest defaultRules without unboundedLookahead, got %+v", bindingsL.DefaultRules)
	}
}

func TestCLIErrorsAndStandaloneAugment(t *testing.T) {
	dir := t.TempDir()
	gramPath := filepath.Join(dir, "cut.gram")
	if err := os.WriteFile(gramPath, []byte("r: 'a' ~ 'b'\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	// Wrong SHA fails.
	if err := run([]string{"-in", gramPath, "-verify-sha256", strings.Repeat("0", 64)}, &stdout); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch, got %v", err)
	}
	// Non-compilable fails without -report-only, succeeds with -report-only.
	if err := run([]string{"-in", gramPath}, &stdout); err == nil || !strings.Contains(err.Error(), "not compilable") {
		t.Fatalf("expected not compilable error, got %v", err)
	}
	stdout.Reset()
	if err := run([]string{"-in", gramPath, "-report-only"}, &stdout); err != nil {
		t.Fatalf("expected -report-only to succeed, got %v", err)
	}
	if !strings.Contains(stdout.String(), `"unsupportedCuts"`) {
		t.Fatalf("expected unsupportedCuts in report-only output:\n%s", stdout.String())
	}
	// Same output file rejected.
	samePath := filepath.Join(dir, "same.out")
	if err := run([]string{"-in", gramPath, "-out", samePath, "-report-out", samePath}, &stdout); err == nil || !strings.Contains(err.Error(), "same file") {
		t.Fatalf("expected same-file rejection, got %v", err)
	}
	// Standalone -augment works.
	augPath := filepath.Join(dir, "aug.json")
	if err := os.WriteFile(augPath, []byte(`{"ruleOrder":["Cat"],"ruleTokens":{"Cat":[{"token":"T1"}]}}`), 0644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run([]string{"-augment", augPath}, &stdout); err != nil {
		t.Fatalf("standalone -augment failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "node Cat = T1") {
		t.Fatalf("unexpected standalone augment output:\n%s", stdout.String())
	}
}
