package yaccimport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func TestGenerateTokenBindingsAndGoGenRoundTrip(t *testing.T) {
	// Empty external token list (grammar using inline literals only) emits a
	// valid empty bindings document parseable by gogen.ReadBindings.
	emptyJSON, err := GenerateTokenBindings(nil)
	if err != nil {
		t.Fatalf("GenerateTokenBindings(nil): %v", err)
	}
	if _, err := gogen.ReadBindings(bytes.NewReader(emptyJSON)); err != nil {
		t.Fatalf("gogen.ReadBindings(empty): %v\n%s", err, emptyJSON)
	}
	if !strings.Contains(string(emptyJSON), `"operands": {}`) {
		t.Fatalf("expected empty operands object, got:\n%s", emptyJSON)
	}

	// Empty token name rejected cleanly.
	if _, err := GenerateTokenBindings([]string{"A", ""}); err == nil {
		t.Fatal("expected error for empty token name")
	}

	// Deterministic deduplication and sorting.
	b1, err := GenerateTokenBindings([]string{"Z_TOK", "A_TOK", "Z_TOK", "M_TOK"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := GenerateTokenBindings([]string{"M_TOK", "A_TOK", "Z_TOK"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("non-deterministic bindings:\n%s\nvs\n%s", b1, b2)
	}
	parsed, err := gogen.ReadBindings(bytes.NewReader(b1))
	if err != nil {
		t.Fatalf("gogen.ReadBindings failed: %v\n%s", err, b1)
	}
	if len(parsed.Operands) != 3 || parsed.DefaultRules == nil {
		t.Fatalf("unexpected parsed bindings: %+v", parsed)
	}
	for _, tok := range []string{"A_TOK", "M_TOK", "Z_TOK"} {
		op := parsed.Operands[tok]
		if op.Kind != "token" || op.Rule != `p.Tok(p.Kind("`+tok+`"))` || op.Pattern != `p.Kind("`+tok+`")` {
			t.Fatalf("unexpected operand for %s: %+v", tok, op)
		}
	}

	// End-to-end compile + gogen.Generate using generated bindings JSON.
	const ySrc = `%token IDENT NUM
%%
stmt: IDENT '=' NUM ';' ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{Roots: []string{"stmt"}, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatal(err)
	}
	bJSON, err := GenerateTokenBindings(res.Report.ExternalTokens)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := gogen.ReadBindings(bytes.NewReader(bJSON))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "stmt.prosa")
	if err := os.WriteFile(prosaPath, []byte(res.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	prog, err := fragments.CompileFragment(prosaPath, "stmt", bindings.External())
	if err != nil {
		t.Fatalf("CompileFragment: %v", err)
	}
	code, err := gogen.Generate(prog, gogen.Options{
		Package:      "sample",
		EntryRule:    "stmt",
		Bindings:     bindings,
		ChoicePolicy: "longest",
	})
	if err != nil {
		t.Fatalf("gogen.Generate: %v", err)
	}
	if !strings.Contains(string(code), "func Prosastmt") {
		t.Fatalf("expected generated Prosastmt function:\n%s", code)
	}
}

func TestReportDetailLibraryDefaultSummaryAndExplicitZeroCounts(t *testing.T) {
	const ySrc = `%token A B
%%
root: A | B ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseSelectManifest([]byte(`{"roots":["root"],"choicePolicy":"longest"}`))
	if err != nil {
		t.Fatal(err)
	}

	// Library default (ReportDetail == "") defaults to "full".
	resFull, err := Convert(g, ConvertOptions{Manifest: m})
	if err != nil {
		t.Fatal(err)
	}
	if len(resFull.Report.RetainedRules) != 1 || resFull.Report.ManifestCounts == nil {
		t.Fatalf("expected full library default with retainedRules and manifestCounts: %+v", resFull.Report)
	}
	if resFull.Report.ManifestCounts.RetainedProductions != 1 || resFull.Report.ManifestCounts.ExcludedProductions != 0 ||
		resFull.Report.ManifestCounts.RetainedAlternatives != 2 || resFull.Report.ManifestCounts.ExcludedAlternatives != 0 {
		t.Fatalf("unexpected manifestCounts: %+v", resFull.Report.ManifestCounts)
	}

	// Summary mode omits retainedRules/excludedRules/excludedAlts while keeping
	// explicit zero exclusion counts in manifestCounts JSON.
	resSum, err := Convert(g, ConvertOptions{Manifest: m, ReportDetail: ReportDetailSummary})
	if err != nil {
		t.Fatal(err)
	}
	if len(resSum.Report.RetainedRules) != 0 || len(resSum.Report.ExcludedRules) != 0 || len(resSum.Report.ExcludedAlts) != 0 {
		t.Fatalf("summary report should omit verbose manifest arrays: %+v", resSum.Report)
	}
	raw, err := json.Marshal(resSum.Report)
	if err != nil {
		t.Fatal(err)
	}
	rawStr := string(raw)
	if strings.Contains(rawStr, `"retainedRules"`) || strings.Contains(rawStr, `"excludedRules"`) || strings.Contains(rawStr, `"excludedAlts"`) {
		t.Fatalf("summary JSON leaked verbose manifest keys: %s", rawStr)
	}
	for _, wantKey := range []string{`"manifestCounts"`, `"excludedProductions":0`, `"excludedAlternatives":0`, `"retainedProductions":1`, `"retainedAlternatives":2`} {
		if !strings.Contains(rawStr, wantKey) {
			t.Fatalf("summary JSON missing %s: %s", wantKey, rawStr)
		}
	}

	// Without a manifest, manifestCounts is omitted completely.
	resNoManifest, err := Convert(g, ConvertOptions{Roots: []string{"root"}, ReportDetail: ReportDetailSummary})
	if err != nil {
		t.Fatal(err)
	}
	rawNoManifest, err := json.Marshal(resNoManifest.Report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNoManifest), `"manifestCounts"`) {
		t.Fatalf("non-manifest report should omit manifestCounts: %s", rawNoManifest)
	}

	// Invalid ReportDetail returns an error.
	if _, err := Convert(g, ConvertOptions{Roots: []string{"root"}, ReportDetail: "bogus"}); err == nil {
		t.Fatal("expected error on invalid ReportDetail")
	}
}
