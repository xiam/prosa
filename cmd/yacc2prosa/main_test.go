package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
	"github.com/xiam/prosa/yaccimport"
)

const cliFixture = `%token A B C
%left '+'
%%
stmt:
    items ';'
    ;
items:
    A
    | items ',' A
    ;
expr:
    B
    | expr '+' expr
    ;
bad_cycle:
    B
    | bad_cycle C bad_cycle
    ;
%%
`

func TestYacc2ProsaCLI(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "sample.y")
	if err := os.WriteFile(inPath, []byte(cliFixture), 0600); err != nil {
		t.Fatal(err)
	}
	sha := yaccimport.SHA256Hex([]byte(cliFixture))

	outPath := filepath.Join(dir, "sample.prosa")
	repPath := filepath.Join(dir, "report.json")
	args := []string{"-in", inPath, "-out", outPath, "-roots", "stmt", "-report", repPath, "-verify-sha256", sha}

	var buf bytes.Buffer
	if err := run(args, &buf); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	first, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `node items = A ("," A)*`) {
		t.Fatalf("unexpected emitted prosa:\n%s", first)
	}

	// Deterministic second run produces byte-identical output and report.
	repFirst, err := os.ReadFile(repPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(args, &buf); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(outPath)
	if err != nil || string(first) != string(second) {
		t.Fatalf("non-deterministic output: %v", err)
	}
	repSecond, err := os.ReadFile(repPath)
	if err != nil || string(repFirst) != string(repSecond) {
		t.Fatalf("non-deterministic report: %v", err)
	}

	// Stdout emission when -out is omitted.
	buf.Reset()
	if err := run([]string{"-in", inPath, "-roots", "stmt"}, &buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(first) {
		t.Fatalf("stdout output differs from -out file")
	}

	// Operator-precedence expr lowers cleanly into Prosa expr.
	buf.Reset()
	if err := run([]string{"-in", inPath, "-roots", "expr"}, &buf); err != nil {
		t.Fatalf("expected expr to lower cleanly, got %v", err)
	}
	if !strings.Contains(buf.String(), "expr expr_rule =") {
		t.Fatalf("expected Prosa expr declaration for expr:\n%s", buf.String())
	}

	// Unlowered closure fails without overwriting existing -out file.
	if err := run([]string{"-in", inPath, "-out", outPath, "-roots", "bad_cycle"}, &buf); err == nil || !strings.Contains(err.Error(), "unlowered non-list left recursion") {
		t.Fatalf("expected unlowered cycle error, got %v", err)
	}
	preserved, err := os.ReadFile(outPath)
	if err != nil || string(preserved) != string(first) {
		t.Fatalf("failed run overwrote -out file: %v", err)
	}

	// Colliding -out and -report destinations (direct path, symlink, or hard link)
	// must fail before writing either artifact and preserve existing fragment bytes.
	symPath := filepath.Join(dir, "sample_sym.prosa")
	if err := os.Symlink(outPath, symPath); err != nil {
		t.Fatal(err)
	}
	hardPath := filepath.Join(dir, "sample_hard.prosa")
	if err := os.Link(outPath, hardPath); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		report string
	}{
		{"direct", outPath},
		{"symlink", symPath},
		{"hardlink", hardPath},
	} {
		if err := run([]string{"-in", inPath, "-out", outPath, "-report", tc.report, "-roots", "expr"}, &buf); err == nil || !strings.Contains(err.Error(), "must not refer to the same file") {
			t.Fatalf("%s: expected same-file collision error, got %v", tc.name, err)
		}
		after, err := os.ReadFile(outPath)
		if err != nil || string(after) != string(first) {
			t.Fatalf("%s: colliding report clobbered existing fragment", tc.name)
		}
	}

	// Dangling relative symlink (-out fragment.prosa -> report.json where neither
	// target exists yet) must also be rejected before writing either artifact.
	danglingDir := t.TempDir()
	danglingOut := filepath.Join(danglingDir, "fragment.prosa")
	danglingRep := filepath.Join(danglingDir, "report.json")
	if err := os.Symlink("report.json", danglingOut); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-in", inPath, "-out", danglingOut, "-report", danglingRep, "-roots", "stmt"}, &buf); err == nil || !strings.Contains(err.Error(), "must not refer to the same file") {
		t.Fatalf("dangling symlink: expected same-file collision error, got %v", err)
	}
	if _, err := os.Stat(danglingRep); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink: report target should not have been created, stat err=%v", err)
	}

	// Directory symlink followed by ".." (link -> actual/nested, -out link/../report.json
	// -report actual/report.json with both absent) must resolve in filesystem order
	// and be rejected before writing either file.
	dirSymRoot := t.TempDir()
	actualNested := filepath.Join(dirSymRoot, "actual", "nested")
	if err := os.MkdirAll(actualNested, 0755); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(dirSymRoot, "link")
	if err := os.Symlink(filepath.Join("actual", "nested"), dirLink); err != nil {
		t.Fatal(err)
	}
	dotDotOut := dirLink + string(filepath.Separator) + ".." + string(filepath.Separator) + "report.json"
	actualRep := filepath.Join(dirSymRoot, "actual", "report.json")
	if err := run([]string{"-in", inPath, "-out", dotDotOut, "-report", actualRep, "-roots", "stmt"}, &buf); err == nil || !strings.Contains(err.Error(), "must not refer to the same file") {
		t.Fatalf("dir symlink + ..: expected same-file collision error, got %v", err)
	}
	if _, err := os.Stat(actualRep); !os.IsNotExist(err) {
		t.Fatalf("dir symlink + ..: actual/report.json should not have been created, stat err=%v", err)
	}

	// -report-only succeeds on unlowered closure and writes valid JSON report to stdout.
	buf.Reset()
	if err := run([]string{"-in", inPath, "-roots", "bad_cycle", "-report-only"}, &buf); err != nil {
		t.Fatalf("-report-only failed: %v", err)
	}
	var rep yaccimport.Report
	if err := json.Unmarshal(buf.Bytes(), &rep); err != nil {
		t.Fatalf("invalid report JSON: %v\n%s", err, buf.String())
	}
	if rep.Compilable || len(rep.NonListLeftRecursive) != 1 || rep.NonListLeftRecursive[0] != "bad_cycle" {
		t.Fatalf("unexpected report: %#v", rep)
	}

	// Empty-only root reports compilable=false and emptyRoots=["S"] in both modes.
	emptyIn := filepath.Join(dir, "empty.y")
	if err := os.WriteFile(emptyIn, []byte("%%\nS: %empty ;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"-in", emptyIn, "-roots", "S", "-report-only"}, &buf); err != nil {
		t.Fatalf("-report-only failed on empty-only root: %v", err)
	}
	var emptyRep yaccimport.Report
	if err := json.Unmarshal(buf.Bytes(), &emptyRep); err != nil {
		t.Fatalf("invalid empty-root report JSON: %v", err)
	}
	if emptyRep.Compilable || len(emptyRep.EmptyRoots) != 1 || emptyRep.EmptyRoots[0] != "S" {
		t.Fatalf("unexpected empty-root report: %#v", emptyRep)
	}
	if err := run([]string{"-in", emptyIn, "-roots", "S"}, &buf); err == nil || !strings.Contains(err.Error(), "empty-only roots") {
		t.Fatalf("expected compile refusal on empty-only root, got %v", err)
	}

	// Invalid invocations fail cleanly, including removed legacy dialect flags.
	for _, bad := range [][]string{
		{},
		{"-in", inPath, "-out", outPath, "-report-only"},
		{"-in", inPath, "-verify-sha256", strings.Repeat("f", 64)},
		{"-in", inPath, "-roots", "missing_root"},
		{"-in", inPath, "-augment-sha256", strings.Repeat("a", 64)},
		{"-augment", filepath.Join(dir, "missing.json"), "-roots", "stmt"},
	} {
		if err := run(bad, &buf); err == nil {
			t.Fatalf("accepted invalid args %v", bad)
		}
	}
	for _, removedFlag := range [][]string{
		{"-kwlist", filepath.Join(dir, "any.h")},
		{"-kwlist-sha256", strings.Repeat("a", 64)},
	} {
		err := run(removedFlag, &buf)
		if err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Fatalf("expected unknown-flag error for removed flag %v, got %v", removedFlag, err)
		}
	}
}

func TestYacc2ProsaAugmentAndManifestCLI(t *testing.T) {
	dir := t.TempDir()

	// Augmentation with explicit upstream inputSha256 (distinct from raw JSON
	// bytes SHA-256), empty sourceName (must be omitted in standalone report),
	// and a token (SHR_TOK) present in two categories.
	upstreamSHA := strings.Repeat("b", 64)
	augNoSourceSrc := `{
  "inputSha256": "` + upstreamSHA + `",
  "ruleOrder": ["cat_alpha", "cat_beta", "cat_shared"],
  "ruleTokens": {
    "cat_alpha": [
      {"token": "TOK_Z", "line": 10},
      {"token": "SHR_TOK", "line": 11},
      {"token": "TOK_Z", "line": 12}
    ],
    "cat_beta": [
      {"token": "TOK_B", "line": 20}
    ],
    "cat_shared": [
      {"token": "SHR_TOK", "line": 11},
      {"token": "TOK_S", "line": 30}
    ]
  }
}
`
	augPath := filepath.Join(dir, "augment.json")
	if err := os.WriteFile(augPath, []byte(augNoSourceSrc), 0600); err != nil {
		t.Fatal(err)
	}
	rawAugSHA := yaccimport.SHA256Hex([]byte(augNoSourceSrc))
	if rawAugSHA == upstreamSHA {
		t.Fatal("rawAugSHA unexpectedly equaled upstreamSHA")
	}

	// Standalone -augment verifies raw file digest via -augment-sha256, rejects
	// explicit upstreamSHA as -augment-sha256, writes raw digest in header,
	// deduplicates repeated TOK_Z while keeping order, and compiles with fragments.
	var buf bytes.Buffer
	if err := run([]string{"-augment", augPath, "-augment-sha256", upstreamSHA}, &buf); err == nil {
		t.Fatal("expected -augment-sha256 to check raw file bytes, not explicit inputSha256")
	}
	if err := run([]string{"-augment", augPath, "-augment-sha256", strings.Repeat("0", 64)}, &buf); err == nil {
		t.Fatal("expected -augment-sha256 mismatch error")
	}
	buf.Reset()
	standaloneRepPath := filepath.Join(dir, "standalone_rep.json")
	if err := run([]string{"-augment", augPath, "-augment-sha256", rawAugSHA, "-report", standaloneRepPath}, &buf); err != nil {
		t.Fatalf("standalone -augment with -report failed: %v", err)
	}
	out := buf.String()
	wantHeader := "// Generated by yacc2prosa -augment — do not hand-edit.\n// augment sha256: " + rawAugSHA + "\n"
	if !strings.HasPrefix(out, wantHeader) {
		t.Fatalf("standalone -augment header mismatch:\n%s", out)
	}
	for _, want := range []string{"node cat_alpha =", "node cat_beta = TOK_B", "node cat_shared ="} {
		if !strings.Contains(out, want) {
			t.Fatalf("standalone -augment output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "TOK_Z") != 1 {
		t.Fatalf("expected standalone -augment to deduplicate TOK_Z:\n%s", out)
	}
	standaloneProsaPath := filepath.Join(dir, "standalone.prosa")
	if err := os.WriteFile(standaloneProsaPath, []byte(out), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(standaloneProsaPath, "cat_alpha", map[string]string{
		"TOK_Z":   "token",
		"SHR_TOK": "token",
		"TOK_B":   "token",
		"TOK_S":   "token",
	}); err != nil {
		t.Fatalf("standalone -augment fragment failed CompileFragment: %v\n%s", err, out)
	}

	// Verify standalone report JSON schema: omits empty sourceName, preserves
	// distinct inputSha256 vs augmentSha256, and counts SHR_TOK once per category.
	sRepRaw, err := os.ReadFile(standaloneRepPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sRepRaw), `"sourceName"`) {
		t.Fatalf("empty sourceName should be omitted from standalone report:\n%s", sRepRaw)
	}
	var sRep struct {
		SourceName    string         `json:"sourceName"`
		InputSHA256   string         `json:"inputSha256"`
		AugmentSHA256 string         `json:"augmentSha256"`
		TotalEntries  int            `json:"totalEntries"`
		Categories    map[string]int `json:"categories"`
	}
	if err := json.Unmarshal(sRepRaw, &sRep); err != nil {
		t.Fatalf("invalid standalone report JSON: %v\n%s", err, sRepRaw)
	}
	if sRep.InputSHA256 != upstreamSHA || sRep.AugmentSHA256 != rawAugSHA {
		t.Fatalf("standalone report digests mismatch: %+v (want input=%s augment=%s)", sRep, upstreamSHA, rawAugSHA)
	}
	// cat_alpha has 3 entries, cat_beta has 1, cat_shared has 2 => total 6.
	if sRep.TotalEntries != 6 || sRep.Categories["cat_alpha"] != 3 || sRep.Categories["cat_beta"] != 1 || sRep.Categories["cat_shared"] != 2 {
		t.Fatalf("standalone report counts mismatch: %+v", sRep)
	}

	// Standalone -report-only without -report writes JSON report to stdout and no Prosa.
	buf.Reset()
	if err := run([]string{"-augment", augPath, "-report-only"}, &buf); err != nil {
		t.Fatalf("standalone -augment -report-only stdout failed: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), sRepRaw) {
		t.Fatalf("standalone -report-only stdout differs from -report file:\n--- got ---\n%s\n--- want ---\n%s", buf.String(), sRepRaw)
	}

	// Standalone -report-only with -report writes only to file and nothing to stdout.
	buf.Reset()
	sRepOnlyFile := filepath.Join(dir, "standalone_only.json")
	if err := run([]string{"-augment", augPath, "-report-only", "-report", sRepOnlyFile}, &buf); err != nil {
		t.Fatalf("standalone -augment -report-only -report failed: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected empty stdout for standalone -report-only -report, got:\n%s", buf.String())
	}
	sRepOnlyRaw, err := os.ReadFile(sRepOnlyFile)
	if err != nil || !bytes.Equal(sRepOnlyRaw, sRepRaw) {
		t.Fatalf("standalone -report-only -report file mismatch: %v", err)
	}

	// Standalone -augment rejects Bison-only dotted/hyphenated, reserved Prosa
	// identifiers, and rule/token namespace collisions (self-shadowing and cross-category).
	for _, badJSON := range []string{
		`{"ruleOrder":["foo.bar"],"ruleTokens":{"foo.bar":[{"token":"OK"}]}}`,
		`{"ruleOrder":["node"],"ruleTokens":{"node":[{"token":"OK"}]}}`,
		`{"ruleOrder":["ok_rule"],"ruleTokens":{"ok_rule":[{"token":"a-b"}]}}`,
		`{"ruleOrder":["ok_rule"],"ruleTokens":{"ok_rule":[{"token":"token"}]}}`,
		`{"ruleOrder":["cat"],"ruleTokens":{"cat":[{"token":"cat"}]}}`,
		`{"ruleOrder":["cat_a","cat_b"],"ruleTokens":{"cat_a":[{"token":"cat_b"}],"cat_b":[{"token":"TOK_B"}]}}`,
	} {
		badAugPath := filepath.Join(dir, "bad_standalone_aug.json")
		if err := os.WriteFile(badAugPath, []byte(badJSON), 0600); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"-augment", badAugPath}, &buf); err == nil {
			t.Fatalf("standalone -augment accepted invalid JSON: %s", badJSON)
		}
	}

	// Standalone -augment preserves explicit non-empty inputSha256 verbatim (untrimmed).
	paddedSHA := " " + upstreamSHA + " "
	paddedAugPath := filepath.Join(dir, "padded_aug.json")
	if err := os.WriteFile(paddedAugPath, []byte(`{"inputSha256":"`+paddedSHA+`","ruleOrder":["cat_a"],"ruleTokens":{"cat_a":[{"token":"TOK_A"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"-augment", paddedAugPath, "-report-only"}, &buf); err != nil {
		t.Fatalf("standalone -augment with padded inputSha256 failed: %v", err)
	}
	var paddedRep struct {
		InputSHA256 string `json:"inputSha256"`
	}
	if err := json.Unmarshal(buf.Bytes(), &paddedRep); err != nil {
		t.Fatalf("invalid padded standalone report JSON: %v\n%s", err, buf.String())
	}
	if paddedRep.InputSHA256 != paddedSHA {
		t.Fatalf("standalone report trimmed explicit inputSha256: got %q, want %q", paddedRep.InputSHA256, paddedSHA)
	}

	// Combined -in + -augment rejects an augmentation token colliding with a
	// retained upstream production (instead of silently resolving to the rule).
	collideYPath := filepath.Join(dir, "collide.y")
	if err := os.WriteFile(collideYPath, []byte("%token BASE\n%%\nstart_rule: category ;\nexist: BASE ;\n%%\n"), 0600); err != nil {
		t.Fatal(err)
	}
	collideAugPath := filepath.Join(dir, "collide_aug.json")
	if err := os.WriteFile(collideAugPath, []byte(`{"ruleOrder":["category"],"ruleTokens":{"category":[{"token":"exist"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	collideOutPath := filepath.Join(dir, "collide.prosa")
	buf.Reset()
	if err := run([]string{"-in", collideYPath, "-roots", "start_rule", "-augment", collideAugPath, "-out", collideOutPath}, &buf); err == nil {
		t.Fatalf("combined -in + -augment accepted token colliding with upstream production; stdout:\n%s", buf.String())
	}
	if _, err := os.Stat(collideOutPath); err == nil {
		t.Fatalf("combined collision run must not write -out file %s", collideOutPath)
	}

	// Combined -in + -augment rejects a synthesized category rule that shadows an
	// upstream declared terminal (%token, %precedence) or Bison's built-in error token.
	for _, tc := range []struct {
		name   string
		ySrc   string
		augSrc string
	}{
		{
			name:   "token-decl",
			ySrc:   "%token CATEGORY OTHER\n%%\nstart_rule: CATEGORY ;\n%%\n",
			augSrc: `{"ruleOrder":["CATEGORY"],"ruleTokens":{"CATEGORY":[{"token":"OTHER"}]}}`,
		},
		{
			name:   "precedence-decl",
			ySrc:   "%token OTHER\n%precedence CATEGORY\n%%\nstart_rule: CATEGORY ;\n%%\n",
			augSrc: `{"ruleOrder":["CATEGORY"],"ruleTokens":{"CATEGORY":[{"token":"OTHER"}]}}`,
		},
		{
			name:   "builtin-error",
			ySrc:   "%token ITEM OTHER\n%%\nstart_rule: ITEM | error ';' ;\n%%\n",
			augSrc: `{"ruleOrder":["error"],"ruleTokens":{"error":[{"token":"OTHER"}]}}`,
		},
	} {
		shadowYPath := filepath.Join(dir, "shadow_"+tc.name+".y")
		if err := os.WriteFile(shadowYPath, []byte(tc.ySrc), 0600); err != nil {
			t.Fatal(err)
		}
		shadowAugPath := filepath.Join(dir, "shadow_"+tc.name+"_aug.json")
		if err := os.WriteFile(shadowAugPath, []byte(tc.augSrc), 0600); err != nil {
			t.Fatal(err)
		}
		shadowOutPath := filepath.Join(dir, "shadow_"+tc.name+".prosa")
		buf.Reset()
		if err := run([]string{"-in", shadowYPath, "-roots", "start_rule", "-augment", shadowAugPath, "-out", shadowOutPath}, &buf); err == nil {
			t.Fatalf("combined -in + -augment (%s) accepted synthesized rule shadowing upstream terminal; stdout:\n%s", tc.name, buf.String())
		}
		if _, err := os.Stat(shadowOutPath); err == nil {
			t.Fatalf("combined terminal-shadow run (%s) must not write -out file %s", tc.name, shadowOutPath)
		}
	}

	// %precedence treats quoted strings as distinct terminals rather than aliases
	// for the preceding named symbol: standalone quoted terminals fail explicitly,
	// while a later %token alias declaration succeeds with both terminals intact.
	precQuotedY := filepath.Join(dir, "prec_quoted.y")
	if err := os.WriteFile(precQuotedY, []byte("%precedence CAT \"<=\"\n%%\nstart_rule: CAT | \"<=\" ;\n%%\n"), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"-in", precQuotedY, "-roots", "start_rule"}, &buf); err == nil {
		t.Fatalf("expected error for standalone quoted terminal in %%precedence, got stdout:\n%s", buf.String())
	}
	precLaterAliasY := filepath.Join(dir, "prec_later_alias.y")
	if err := os.WriteFile(precLaterAliasY, []byte("%precedence CAT \"<=\"\n%token LTE \"<=\"\n%%\nstart_rule: CAT | LTE ;\n%%\n"), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"-in", precLaterAliasY, "-roots", "start_rule"}, &buf); err != nil {
		t.Fatalf("%%precedence followed by %%token alias failed: %v", err)
	}
	if !strings.Contains(buf.String(), "CAT") || !strings.Contains(buf.String(), "| LTE") {
		t.Fatalf("expected distinct CAT and LTE alternatives, got:\n%s", buf.String())
	}

	// Combined -in + -augment + -select-manifest + -bindings-out + -report (default CLI report-detail=summary).
	ySrc := `%token IDENT SELECT TOK_Z SHARED_TOK TOK_B
%%
stmt:
    SELECT cat_alpha
    | excluded_rule
    ;
excluded_rule:
    TOK_B
    ;
cat_alpha:
    IDENT
    ;
%%
`
	yPath := filepath.Join(dir, "g.y")
	if err := os.WriteFile(yPath, []byte(ySrc), 0600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(`{"roots":["stmt"],"choicePolicy":"longest","excludeRules":["excluded_rule"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	repPath := filepath.Join(dir, "rep.json")
	outPath := filepath.Join(dir, "out.prosa")
	bindPath := filepath.Join(dir, "out.bindings.json")
	buf.Reset()
	if err := run([]string{
		"-in", yPath,
		"-augment", augPath,
		"-augment-sha256", rawAugSHA,
		"-select-manifest", manifestPath,
		"-out", outPath,
		"-bindings-out", bindPath,
		"-report", repPath,
	}, &buf); err != nil {
		t.Fatalf("manifest summary run failed: %v", err)
	}
	repSummaryRaw, err := os.ReadFile(repPath)
	if err != nil {
		t.Fatal(err)
	}
	var repSummary yaccimport.Report
	if err := json.Unmarshal(repSummaryRaw, &repSummary); err != nil {
		t.Fatal(err)
	}
	if !repSummary.Compilable || repSummary.ChoicePolicy != "longest" || len(repSummary.Augmentations) != 1 || repSummary.Augmentations[0].InputSHA256 != upstreamSHA {
		t.Fatalf("unexpected manifest summary report (must preserve explicit upstream inputSha256): %#v", repSummary)
	}
	if repSummary.ManifestCounts == nil {
		t.Fatalf("expected manifestCounts in summary report: %s", repSummaryRaw)
	}
	if repSummary.ManifestCounts.ExcludedProductions != 1 || repSummary.ManifestCounts.ExcludedAlternatives != 2 ||
		repSummary.ManifestCounts.RetainedProductions+repSummary.ManifestCounts.ExcludedProductions != repSummary.TotalProductions ||
		repSummary.ManifestCounts.RetainedAlternatives+repSummary.ManifestCounts.ExcludedAlternatives != repSummary.TotalAlternatives {
		t.Fatalf("unexpected manifestCounts in summary report: %+v (totalP=%d totalA=%d)", repSummary.ManifestCounts, repSummary.TotalProductions, repSummary.TotalAlternatives)
	}
	for _, omittedKey := range []string{`"retainedRules"`, `"excludedRules"`, `"excludedAlts"`} {
		if strings.Contains(string(repSummaryRaw), omittedKey) {
			t.Fatalf("default summary report must omit %s:\n%s", omittedKey, repSummaryRaw)
		}
	}

	// Zero-exclusions manifest in default summary mode keeps explicit zero counts.
	zeroManifestPath := filepath.Join(dir, "zero_manifest.json")
	if err := os.WriteFile(zeroManifestPath, []byte(`{"roots":["stmt"],"choicePolicy":"longest"}`), 0600); err != nil {
		t.Fatal(err)
	}
	zeroRepPath := filepath.Join(dir, "zero_rep.json")
	buf.Reset()
	if err := run([]string{
		"-in", yPath,
		"-augment", augPath,
		"-select-manifest", zeroManifestPath,
		"-report", zeroRepPath,
		"-report-only",
	}, &buf); err != nil {
		t.Fatalf("zero-exclusion manifest summary run failed: %v", err)
	}
	zeroRaw, err := os.ReadFile(zeroRepPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"manifestCounts"`, `"excludedProductions": 0`, `"excludedAlternatives": 0`} {
		if !strings.Contains(string(zeroRaw), want) {
			t.Fatalf("zero-exclusion summary JSON missing %s:\n%s", want, zeroRaw)
		}
	}

	// Explicit -report-detail full preserves explicit inputSha256 provenance and
	// includes complete per-rule and per-alt inventories.
	fullRepPath := filepath.Join(dir, "rep_full.json")
	buf.Reset()
	if err := run([]string{
		"-in", yPath,
		"-augment", augPath,
		"-augment-sha256", rawAugSHA,
		"-select-manifest", manifestPath,
		"-out", outPath,
		"-report", fullRepPath,
		"-report-detail", "full",
	}, &buf); err != nil {
		t.Fatalf("manifest full run failed: %v", err)
	}
	repRaw, err := os.ReadFile(fullRepPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep yaccimport.Report
	if err := json.Unmarshal(repRaw, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Compilable || rep.ChoicePolicy != "longest" || len(rep.Augmentations) != 1 || rep.Augmentations[0].InputSHA256 != upstreamSHA {
		t.Fatalf("unexpected full manifest report: %#v", rep)
	}
	if len(rep.ExcludedRules) != 1 || rep.ExcludedRules[0].Rule != "excluded_rule" {
		t.Fatalf("expected excluded_rule in report, got %#v", rep.ExcludedRules)
	}
	if len(rep.RetainedRules)+len(rep.ExcludedRules) != rep.TotalProductions {
		t.Fatalf("rule inventory mismatch: retained=%d excluded=%d total=%d", len(rep.RetainedRules), len(rep.ExcludedRules), rep.TotalProductions)
	}
	retainedAltCount := 0
	for _, rr := range rep.RetainedRules {
		retainedAltCount += len(rr.RetainedAlts)
	}
	if retainedAltCount+len(rep.ExcludedAlts) != rep.TotalAlternatives {
		t.Fatalf("alt inventory mismatch: retained=%d excluded=%d total=%d", retainedAltCount, len(rep.ExcludedAlts), rep.TotalAlternatives)
	}
	if len(rep.ExcludedAlts) != 2 || rep.ExcludedAlts[0].Rule != "excluded_rule" || rep.ExcludedAlts[0].AltIndex != 0 || rep.ExcludedAlts[1].Rule != "stmt" || rep.ExcludedAlts[1].AltIndex != 1 {
		t.Fatalf("expected excluded alts excluded_rule[0] and stmt[1] in report, got %#v", rep.ExcludedAlts)
	}

	// Trailing closing delimiters in -select-manifest must fail, while trailing whitespace passes.
	for _, bad := range []string{`{"roots":["stmt"]}]`, `{"roots":["stmt"]}}`} {
		badPath := filepath.Join(dir, "bad_manifest.json")
		if err := os.WriteFile(badPath, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		buf.Reset()
		if err := run([]string{"-in", yPath, "-select-manifest", badPath, "-report-only"}, &buf); err == nil {
			t.Fatalf("expected CLI to reject malformed manifest %q", bad)
		}
	}
	wsPath := filepath.Join(dir, "ws_manifest.json")
	if err := os.WriteFile(wsPath, []byte("{\"roots\":[\"stmt\"],\"excludeRules\":[\"excluded_rule\"]} \n\t "), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run([]string{"-in", yPath, "-select-manifest", wsPath, "-report-only"}, &buf); err != nil {
		t.Fatalf("expected CLI to accept valid manifest with trailing whitespace, got %v", err)
	}
}

func TestYacc2ProsaBindingsOutAndReportDetailCLI(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "sample.y")
	if err := os.WriteFile(inPath, []byte(cliFixture), 0600); err != nil {
		t.Fatal(err)
	}
	augPath := filepath.Join(dir, "aug.json")
	if err := os.WriteFile(augPath, []byte(`{"ruleOrder":["cat"],"ruleTokens":{"cat":[{"token":"TOK"}]}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Happy path: -bindings-out emits valid Prosa host-bindings JSON that compiles
	// directly with fragments.CompileFragment + gogen.Generate.
	outPath := filepath.Join(dir, "stmt.prosa")
	bindingsPath := filepath.Join(dir, "stmt.bindings.json")
	repPath := filepath.Join(dir, "stmt.report.json")
	var buf bytes.Buffer
	if err := run([]string{
		"-in", inPath,
		"-roots", "stmt",
		"-out", outPath,
		"-bindings-out", bindingsPath,
		"-report", repPath,
	}, &buf); err != nil {
		t.Fatalf("-bindings-out run failed: %v", err)
	}
	bRaw, err := os.ReadFile(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := gogen.ReadBindings(bytes.NewReader(bRaw))
	if err != nil {
		t.Fatalf("gogen.ReadBindings failed: %v\n%s", err, bRaw)
	}
	if _, ok := bindings.Operands["A"]; !ok {
		t.Fatalf("expected operand A in bindings:\n%s", bRaw)
	}
	prog, err := fragments.CompileFragment(outPath, "stmt", bindings.External())
	if err != nil {
		t.Fatalf("CompileFragment failed: %v", err)
	}
	code, err := gogen.Generate(prog, gogen.Options{
		Package:   "stmtpkg",
		EntryRule: "stmt",
		Bindings:  bindings,
	})
	if err != nil {
		t.Fatalf("gogen.Generate failed: %v", err)
	}
	if !strings.Contains(string(code), "func Prosastmt") {
		t.Fatalf("generated code missing Prosastmt:\n%s", code)
	}

	// Inline-literal-only grammar (zero external tokens) emits valid empty bindings JSON.
	litPath := filepath.Join(dir, "lit.y")
	if err := os.WriteFile(litPath, []byte("%%\ns: ';' ;\n%%\n"), 0600); err != nil {
		t.Fatal(err)
	}
	litOut := filepath.Join(dir, "lit.prosa")
	litBindings := filepath.Join(dir, "lit.bindings.json")
	buf.Reset()
	if err := run([]string{"-in", litPath, "-roots", "s", "-out", litOut, "-bindings-out", litBindings}, &buf); err != nil {
		t.Fatalf("inline-literal -bindings-out failed: %v", err)
	}
	litBRaw, err := os.ReadFile(litBindings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gogen.ReadBindings(bytes.NewReader(litBRaw)); err != nil {
		t.Fatalf("gogen.ReadBindings on empty bindings failed: %v\n%s", err, litBRaw)
	}
	if !strings.Contains(string(litBRaw), `"operands": {}`) {
		t.Fatalf("expected empty operands object:\n%s", litBRaw)
	}

	// Write-only-on-success: failing conversion writes -report but neither creates
	// nor overwrites -bindings-out.
	uncreatedBindings := filepath.Join(dir, "never_created.bindings.json")
	failRep := filepath.Join(dir, "fail.report.json")
	if err := run([]string{
		"-in", inPath,
		"-roots", "bad_cycle",
		"-out", outPath,
		"-bindings-out", uncreatedBindings,
		"-report", failRep,
	}, &buf); err == nil {
		t.Fatal("expected bad_cycle conversion to fail")
	}
	if _, err := os.Stat(uncreatedBindings); !os.IsNotExist(err) {
		t.Fatalf("failed conversion created -bindings-out: stat err=%v", err)
	}
	if _, err := os.Stat(failRep); err != nil {
		t.Fatalf("failed conversion should still write -report: %v", err)
	}
	// Pre-existing -bindings-out must remain intact on failed conversion.
	if err := run([]string{
		"-in", inPath,
		"-roots", "bad_cycle",
		"-bindings-out", bindingsPath,
	}, &buf); err == nil {
		t.Fatal("expected bad_cycle conversion to fail")
	}
	preservedB, err := os.ReadFile(bindingsPath)
	if err != nil || !bytes.Equal(preservedB, bRaw) {
		t.Fatalf("failed conversion overwrote existing -bindings-out: %v", err)
	}

	// 3-way same-file collision checks involving -bindings-out (direct, symlink, hardlink, dangling).
	outSym := filepath.Join(dir, "out_sym.json")
	if err := os.Symlink(outPath, outSym); err != nil {
		t.Fatal(err)
	}
	outHard := filepath.Join(dir, "out_hard.json")
	if err := os.Link(outPath, outHard); err != nil {
		t.Fatal(err)
	}
	repSym := filepath.Join(dir, "rep_sym.json")
	if err := os.Symlink(repPath, repSym); err != nil {
		t.Fatal(err)
	}
	repHard := filepath.Join(dir, "rep_hard.json")
	if err := os.Link(repPath, repHard); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"out-bindings-direct", []string{"-in", inPath, "-roots", "stmt", "-out", outPath, "-bindings-out", outPath}},
		{"out-bindings-symlink", []string{"-in", inPath, "-roots", "stmt", "-out", outPath, "-bindings-out", outSym}},
		{"out-bindings-hardlink", []string{"-in", inPath, "-roots", "stmt", "-out", outPath, "-bindings-out", outHard}},
		{"rep-bindings-direct", []string{"-in", inPath, "-roots", "stmt", "-report", repPath, "-bindings-out", repPath}},
		{"rep-bindings-symlink", []string{"-in", inPath, "-roots", "stmt", "-report", repPath, "-bindings-out", repSym}},
		{"rep-bindings-hardlink", []string{"-in", inPath, "-roots", "stmt", "-report", repPath, "-bindings-out", repHard}},
	} {
		if err := run(tc.args, &buf); err == nil || !strings.Contains(err.Error(), "must not refer to the same file") {
			t.Fatalf("%s: expected same-file collision error, got %v", tc.name, err)
		}
	}
	// Dangling symlink collision between -report and -bindings-out.
	danglingDir := t.TempDir()
	danglingBind := filepath.Join(danglingDir, "bindings.json")
	danglingRep := filepath.Join(danglingDir, "report.json")
	if err := os.Symlink("report.json", danglingBind); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-in", inPath, "-roots", "stmt", "-report", danglingRep, "-bindings-out", danglingBind}, &buf); err == nil || !strings.Contains(err.Error(), "must not refer to the same file") {
		t.Fatalf("dangling symlink collision: expected error, got %v", err)
	}
	if _, err := os.Stat(danglingRep); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink collision created target: %v", err)
	}

	// Invalid flag combinations involving -bindings-out, -report-detail, and standalone -augment.
	for _, bad := range [][]string{
		{"-in", inPath, "-roots", "stmt", "-report-detail", "bogus"},
		{"-in", inPath, "-roots", "stmt", "-report-only", "-bindings-out", filepath.Join(dir, "x.json")},
		{"-augment", augPath, "-bindings-out", filepath.Join(dir, "x.json")},
		{"-augment", augPath, "-report-detail", "summary"},
		{"-augment", augPath, "-report-detail", "full"},
		{"-augment", augPath, "-roots", "cat"},
		{"-augment", augPath, "-select-manifest", filepath.Join(dir, "m.json")},
	} {
		if err := run(bad, &buf); err == nil {
			t.Fatalf("accepted invalid args %v", bad)
		}
	}
}
