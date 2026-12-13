package yaccimport

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
)

func TestCategoryAugmentationMultiOrderProvenanceAndExcludedTokens(t *testing.T) {
	const ySrc = `%token BASE
%%
top:
    cat_a
    | cat_b
    | dropped_cat
    ;
cat_a:
    BASE
    ;
dropped_cat:
    BASE
    ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}
	exTok := "EXCL_TOK"
	aug1 := &CategoryAugmentation{
		SourceName:  "aug-one",
		InputSHA256: SHA256Hex([]byte("aug-one")),
		RuleOrder:   []string{"cat_a", "cat_b", "dropped_cat"},
		RuleTokens: map[string][]AugmentedToken{
			// Authoritative non-alphabetical order (Z_TOK before A_TOK) must be preserved.
			"cat_a":       {{Token: "Z_TOK", Line: 10}, {Token: "A_TOK", Line: 11}, {Token: "Z_TOK", Line: 12}},
			"cat_b":       {{Token: "B1_TOK", Line: 20}},
			"dropped_cat": {{Token: exTok, Line: 30}},
		},
	}
	aug2 := &CategoryAugmentation{
		SourceName:  "aug-two",
		InputSHA256: SHA256Hex([]byte("aug-two")),
		RuleOrder:   []string{"cat_a", "cat_b"},
		RuleTokens: map[string][]AugmentedToken{
			"cat_a": {{Token: "A_TOK", Line: 40}, {Token: "C_TOK", Line: 41}},
			"cat_b": {{Token: "B2_TOK", Line: 50}},
		},
	}

	// Verify internal applyCategoryAugmentations declares EXCL_TOK in Grammar.Tokens
	// even though dropped_cat is in excludedRules, and preserves exact line provenance.
	merged, _ := applyCategoryAugmentations(g, []*CategoryAugmentation{aug1, aug2}, map[string]bool{"dropped_cat": true}, nil)
	tokLines := map[string]int{}
	for _, td := range merged.Tokens {
		tokLines[td.Name] = td.Line
	}
	for tok, wantLine := range map[string]int{
		"Z_TOK":    10,
		"A_TOK":    11,
		"B1_TOK":   20,
		"EXCL_TOK": 30,
		"C_TOK":    41,
		"B2_TOK":   50,
	} {
		if got, ok := tokLines[tok]; !ok || got != wantLine {
			t.Fatalf("Grammar.Tokens[%q] = (%d, %v), want (%d, true)", tok, got, ok, wantLine)
		}
	}
	if merged.ByName["dropped_cat"] != nil && len(merged.ByName["dropped_cat"].Alternatives) != 1 {
		t.Fatalf("excluded rule dropped_cat should not gain augmented alternatives: %+v", merged.ByName["dropped_cat"])
	}
	catB := merged.ByName["cat_b"]
	if catB == nil || catB.Line != 20 {
		t.Fatalf("synthesized rule cat_b line = %+v, want line 20", catB)
	}
	var gotCatA []string
	for _, alt := range merged.ByName["cat_a"].Alternatives {
		gotCatA = append(gotCatA, alt.Symbols[0].Name)
	}
	wantCatA := []string{"BASE", "Z_TOK", "A_TOK", "C_TOK"}
	if !reflect.DeepEqual(gotCatA, wantCatA) {
		t.Fatalf("cat_a order = %v, want %v", gotCatA, wantCatA)
	}

	// Verify Convert with manifest exclusion + two augmentations reports exact
	// per-augmentation and total added counts while preserving order in emitted Prosa.
	m, err := ParseSelectManifest([]byte(`{"roots":["top"],"choicePolicy":"longest","excludeRules":["dropped_cat"]}`))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{
		Augmentations: []*CategoryAugmentation{aug1, aug2},
		Manifest:      m,
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	rep := res.Report
	// aug1 added cat_b (1 prod) + Z_TOK, A_TOK on cat_a + B1_TOK on cat_b = 3 alts.
	// aug2 added 0 prods + C_TOK on cat_a + B2_TOK on cat_b = 2 alts.
	if rep.AddedProductions != 1 || rep.AddedAlternatives != 5 {
		t.Fatalf("unexpected total added counts: prods=%d alts=%d", rep.AddedProductions, rep.AddedAlternatives)
	}
	if len(rep.Augmentations) != 2 {
		t.Fatalf("expected 2 augmentation report entries, got %+v", rep.Augmentations)
	}
	if rep.Augmentations[0].SourceName != "aug-one" || rep.Augmentations[0].AddedProductions != 1 || rep.Augmentations[0].AddedAlternatives != 3 {
		t.Fatalf("unexpected aug1 report: %+v", rep.Augmentations[0])
	}
	if rep.Augmentations[1].SourceName != "aug-two" || rep.Augmentations[1].AddedProductions != 0 || rep.Augmentations[1].AddedAlternatives != 2 {
		t.Fatalf("unexpected aug2 report: %+v", rep.Augmentations[1])
	}
	if strings.Contains(res.Prosa, "EXCL_TOK") {
		t.Fatalf("excluded rule token leaked into emitted Prosa:\n%s", res.Prosa)
	}
	zIdx := strings.Index(res.Prosa, "Z_TOK")
	aIdx := strings.Index(res.Prosa, "A_TOK")
	cIdx := strings.Index(res.Prosa, "C_TOK")
	if !(zIdx >= 0 && aIdx > zIdx && cIdx > aIdx) {
		t.Fatalf("expected authoritative Z_TOK -> A_TOK -> C_TOK order in Prosa:\n%s", res.Prosa)
	}
}

func TestParseCategoryAugmentationValidationAndDigests(t *testing.T) {
	// Default InputSHA256 when omitted in JSON.
	rawDefault := []byte(`{"sourceName":"neutral","ruleOrder":["cat_a"],"ruleTokens":{"cat_a":[{"token":"Z_TOK","line":3},{"token":"A_TOK","line":4}]}}`)
	aug, err := ParseCategoryAugmentation(rawDefault)
	if err != nil {
		t.Fatalf("ParseCategoryAugmentation valid default sha failed: %v", err)
	}
	if aug.InputSHA256 != SHA256Hex(rawDefault) {
		t.Fatalf("default InputSHA256 = %q, want %q", aug.InputSHA256, SHA256Hex(rawDefault))
	}

	// Explicit InputSHA256 preserved verbatim (including surrounding spaces) distinct from raw bytes digest.
	explicitSHA := strings.Repeat("a", 64)
	paddedSHA := "  " + explicitSHA + "  "
	rawExplicit := []byte(`{"inputSha256":"` + paddedSHA + `","ruleOrder":["cat_a"],"ruleTokens":{"cat_a":[{"token":"T1"}]}}`)
	augExp, err := ParseCategoryAugmentation(rawExplicit)
	if err != nil {
		t.Fatalf("ParseCategoryAugmentation valid explicit sha failed: %v", err)
	}
	if augExp.InputSHA256 != paddedSHA || augExp.InputSHA256 == SHA256Hex(rawExplicit) {
		t.Fatalf("explicit InputSHA256 = %q, want verbatim %q (distinct from raw %q)", augExp.InputSHA256, paddedSHA, SHA256Hex(rawExplicit))
	}

	// Rule-map keys remain case-sensitive ("cat" and "Cat" are distinct rules).
	rawCaseRules := []byte(`{"ruleOrder":["cat","Cat"],"ruleTokens":{"cat":[{"token":"T1"}],"Cat":[{"token":"T2"}]}}`)
	augCase, err := ParseCategoryAugmentation(rawCaseRules)
	if err != nil {
		t.Fatalf("ParseCategoryAugmentation should preserve case-sensitive rule keys: %v", err)
	}
	if len(augCase.RuleTokens["cat"]) != 1 || len(augCase.RuleTokens["Cat"]) != 1 {
		t.Fatalf("unexpected case-sensitive rule map: %+v", augCase.RuleTokens)
	}

	// Strict rejection cases.
	badInputs := []struct {
		name string
		src  string
	}{
		{"unknown-field", `{"bogus":1,"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T"}]}}`},
		{"trailing-token", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T"}]}} {}`},
		{"trailing-delimiter", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T"}]}}]`},
		{"duplicate-top-key", `{"ruleOrder":["a"],"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T"}]}}`},
		{"duplicate-ruleTokens-key", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T1"}],"a":[{"token":"T2"}]}}`},
		{"case-alias-token-alone", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"Token":"T1"}]}}`},
		{"case-alias-token-and-line-overwrite", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"FIRST","Token":"SECOND","line":-3,"Line":3}]}}`},
		{"case-alias-line-alone", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T1","Line":3}]}}`},
		{"case-alias-top-level-ruleOrder", `{"RuleOrder":["a"],"ruleTokens":{"a":[{"token":"T1"}]}}`},
		{"case-alias-top-level-ruleTokens", `{"ruleOrder":["a"],"RuleTokens":{"a":[{"token":"T1"}]}}`},
		{"case-alias-top-level-inputSha256", `{"InputSHA256":"` + explicitSHA + `","ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T1"}]}}`},
		{"empty-ruleOrder", `{"ruleOrder":[],"ruleTokens":{}}`},
		{"duplicate-ruleOrder-entry", `{"ruleOrder":["a","a"],"ruleTokens":{"a":[{"token":"T"}]}}`},
		{"missing-ruleTokens-entry", `{"ruleOrder":["a","b"],"ruleTokens":{"a":[{"token":"T"}]}}`},
		{"empty-token-slice", `{"ruleOrder":["a"],"ruleTokens":{"a":[]}}`},
		{"orphan-ruleTokens-key", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T"}],"orphan":[{"token":"U"}]}}`},
		{"empty-rule-name", `{"ruleOrder":[""],"ruleTokens":{"":[{"token":"T"}]}}`},
		{"whitespace-rule-name", `{"ruleOrder":["a b"],"ruleTokens":{"a b":[{"token":"T"}]}}`},
		{"empty-token", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":""}]}}`},
		{"whitespace-token", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"Z A"}]}}`},
		{"punctuation-token", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"A;B"}]}}`},
		{"digit-leading-token", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"1TOK"}]}}`},
		{"negative-line", `{"ruleOrder":["a"],"ruleTokens":{"a":[{"token":"T","line":-1}]}}`},
		{"self-shadowing-token", `{"ruleOrder":["cat"],"ruleTokens":{"cat":[{"token":"cat"}]}}`},
		{"cross-category-shadowing-forward", `{"ruleOrder":["cat_a","cat_b"],"ruleTokens":{"cat_a":[{"token":"cat_b"}],"cat_b":[{"token":"TOK_B"}]}}`},
		{"cross-category-shadowing-backward", `{"ruleOrder":["cat_a","cat_b"],"ruleTokens":{"cat_a":[{"token":"TOK_A"}],"cat_b":[{"token":"cat_a"}]}}`},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseCategoryAugmentation([]byte(tc.src)); err == nil {
				t.Fatalf("ParseCategoryAugmentation accepted invalid %s input: %s", tc.name, tc.src)
			}
		})
	}
}

func TestAugmentationIdentifiersStandaloneVsCombinedAndOrderSemantics(t *testing.T) {
	// 1. Standalone rejects Bison-only dotted/hyphenated and Prosa-reserved names,
	//    while combined Convert accepts and normalizes them into Report.SanitizedNames.
	bisonAugRaw := []byte(`{
		"sourceName": "bison-names",
		"ruleOrder": ["foo.bar", "node"],
		"ruleTokens": {
			"foo.bar": [{"token": "tok-one", "line": 1}, {"token": "token", "line": 2}],
			"node": [{"token": "tok.two", "line": 3}]
		}
	}`)
	bisonAug, err := ParseCategoryAugmentation(bisonAugRaw)
	if err != nil {
		t.Fatalf("ParseCategoryAugmentation should accept valid Bison identifiers: %v", err)
	}
	if err := ValidateStandaloneCategoryAugmentation(bisonAug); err == nil {
		t.Fatal("ValidateStandaloneCategoryAugmentation must reject dotted/hyphenated/reserved names")
	}
	for _, badStandalone := range []*CategoryAugmentation{
		{RuleOrder: []string{"foo.bar"}, RuleTokens: map[string][]AugmentedToken{"foo.bar": {{Token: "OK"}}}},
		{RuleOrder: []string{"foo-bar"}, RuleTokens: map[string][]AugmentedToken{"foo-bar": {{Token: "OK"}}}},
		{RuleOrder: []string{"node"}, RuleTokens: map[string][]AugmentedToken{"node": {{Token: "OK"}}}},
		{RuleOrder: []string{"ok_rule"}, RuleTokens: map[string][]AugmentedToken{"ok_rule": {{Token: "token"}}}},
		{RuleOrder: []string{"ok_rule"}, RuleTokens: map[string][]AugmentedToken{"ok_rule": {{Token: "a.b"}}}},
		{RuleOrder: []string{"cat"}, RuleTokens: map[string][]AugmentedToken{"cat": {{Token: "cat"}}}},
		{RuleOrder: []string{"cat_a", "cat_b"}, RuleTokens: map[string][]AugmentedToken{"cat_a": {{Token: "cat_b"}}, "cat_b": {{Token: "TOK_B"}}}},
	} {
		if err := ValidateStandaloneCategoryAugmentation(badStandalone); err == nil {
			t.Fatalf("ValidateStandaloneCategoryAugmentation accepted invalid standalone aug %+v", badStandalone)
		}
	}

	const bisonYSrc = `%token BASE
%%
top: foo.bar | node ;
foo.bar: BASE ;
%%
`
	bg, err := Parse(bisonYSrc)
	if err != nil {
		t.Fatal(err)
	}
	bres, err := Convert(bg, ConvertOptions{
		Roots:         []string{"top"},
		Augmentations: []*CategoryAugmentation{bisonAug},
	})
	if err != nil {
		t.Fatalf("combined Convert with Bison-only identifiers failed: %v", err)
	}
	for _, sym := range []string{"foo.bar", "node", "tok-one", "token", "tok.two"} {
		if bres.Report.SanitizedNames[sym] == "" {
			t.Fatalf("expected %q in Report.SanitizedNames, got %+v", sym, bres.Report.SanitizedNames)
		}
	}
	dir := t.TempDir()
	combPath := filepath.Join(dir, "combined.prosa")
	if err := os.WriteFile(combPath, []byte(bres.Prosa), 0600); err != nil {
		t.Fatal(err)
	}
	ext := map[string]string{}
	for _, tok := range bres.Report.ExternalTokens {
		ext[tok] = "token"
	}
	if _, err := fragments.CompileFragment(combPath, "top", ext); err != nil {
		t.Fatalf("combined sanitized fragment failed CompileFragment: %v\n%s", err, bres.Prosa)
	}

	// 2. Standalone EmitCategoryProsa preserves exact RuleOrder and first-occurrence
	//    token order while deduplicating repeated tokens, and compiles cleanly.
	standaloneAug, err := ParseCategoryAugmentation([]byte(`{
		"ruleOrder": ["cat_second", "cat_first"],
		"ruleTokens": {
			"cat_second": [{"token": "Z_TOK"}, {"token": "A_TOK"}, {"token": "Z_TOK"}],
			"cat_first": [{"token": "B_TOK"}, {"token": "A_TOK"}]
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateStandaloneCategoryAugmentation(standaloneAug); err != nil {
		t.Fatalf("ValidateStandaloneCategoryAugmentation valid failed: %v", err)
	}
	emitted := EmitCategoryProsa(standaloneAug)
	idxSecond := strings.Index(emitted, "node cat_second =")
	idxFirst := strings.Index(emitted, "node cat_first =")
	if !(idxSecond >= 0 && idxFirst > idxSecond) {
		t.Fatalf("standalone emission did not preserve RuleOrder (cat_second before cat_first):\n%s", emitted)
	}
	if strings.Count(emitted, "Z_TOK") != 1 {
		t.Fatalf("standalone emission did not deduplicate repeated Z_TOK:\n%s", emitted)
	}
	if strings.Index(emitted, "Z_TOK") > strings.Index(emitted, "A_TOK") {
		t.Fatalf("standalone emission did not preserve first-occurrence token order:\n%s", emitted)
	}
	standalonePath := filepath.Join(dir, "standalone.prosa")
	if err := os.WriteFile(standalonePath, []byte(emitted), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fragments.CompileFragment(standalonePath, "cat_second", map[string]string{
		"Z_TOK": "token",
		"A_TOK": "token",
		"B_TOK": "token",
	}); err != nil {
		t.Fatalf("standalone fragment failed CompileFragment: %v\n%s", err, emitted)
	}

	// 3. Combined Convert with two existing rules in reverse RuleOrder, a synthesized
	//    rule, repeated tokens, and manifest excludeRules + excludeAlts:
	//    - existing .y rules keep .y order (cat_first before cat_second);
	//    - synthesized rule (cat_synth) is appended in RuleOrder;
	//    - existing .y alts stay before appended unique augmentation tokens;
	//    - manifest-excluded rule and excluded alt token are never resurrected.
	const revYSrc = `%token BASE1 BASE2 DRP_TOK
%%
top: cat_first | cat_second | cat_synth | dropped_rule ;
cat_first: BASE1 | DRP_TOK ;
cat_second: BASE2 ;
dropped_rule: BASE1 ;
%%
`
	rg, err := Parse(revYSrc)
	if err != nil {
		t.Fatal(err)
	}
	revAug, err := ParseCategoryAugmentation([]byte(`{
		"ruleOrder": ["cat_second", "cat_first", "cat_synth", "dropped_rule"],
		"ruleTokens": {
			"cat_second": [{"token": "S2"}, {"token": "S1"}, {"token": "S2"}],
			"cat_first": [{"token": "DRP_TOK"}, {"token": "F2"}, {"token": "F1"}, {"token": "F2"}],
			"cat_synth": [{"token": "N2"}, {"token": "N1"}, {"token": "N2"}],
			"dropped_rule": [{"token": "NO_SEEN"}]
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	revManifest, err := ParseSelectManifest([]byte(`{
		"roots": ["top"],
		"choicePolicy": "longest",
		"excludeRules": ["dropped_rule"],
		"excludeAlts": {"cat_first": [1]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	rres, err := Convert(rg, ConvertOptions{
		Augmentations: []*CategoryAugmentation{revAug},
		Manifest:      revManifest,
	})
	if err != nil {
		t.Fatalf("reverse-order combined Convert failed: %v", err)
	}
	posFirst := strings.Index(rres.Prosa, "node cat_first =")
	posSecond := strings.Index(rres.Prosa, "node cat_second =")
	posSynth := strings.Index(rres.Prosa, "node cat_synth =")
	if !(posFirst >= 0 && posSecond > posFirst && posSynth > posSecond) {
		t.Fatalf("combined Convert did not preserve existing .y rule order then append synthesized rule:\n%s", rres.Prosa)
	}
	if strings.Contains(rres.Prosa, "DRP_TOK") || strings.Contains(rres.Prosa, "NO_SEEN") {
		t.Fatalf("manifest-excluded alt/rule leaked into combined Prosa:\n%s", rres.Prosa)
	}
	catFirstBlock := rres.Prosa[posFirst:posSecond]
	if !(strings.Index(catFirstBlock, "BASE1") < strings.Index(catFirstBlock, "F2") &&
		strings.Index(catFirstBlock, "F2") < strings.Index(catFirstBlock, "F1") &&
		strings.Count(catFirstBlock, "F2") == 1) {
		t.Fatalf("cat_first did not keep existing BASE1 before deduplicated F2 -> F1:\n%s", catFirstBlock)
	}
	catSynthBlock := rres.Prosa[posSynth:]
	if !(strings.Index(catSynthBlock, "N2") < strings.Index(catSynthBlock, "N1") && strings.Count(catSynthBlock, "N2") == 1) {
		t.Fatalf("cat_synth did not preserve deduplicated N2 -> N1:\n%s", catSynthBlock)
	}
}

func TestCombinedAugmentationTokenRuleCollisions(t *testing.T) {
	const ySrc = `%token BASE
%%
start_rule: category ;
exist: BASE ;
%%
`
	g, err := Parse(ySrc)
	if err != nil {
		t.Fatal(err)
	}

	// Token colliding with a retained upstream production must be rejected.
	collideUpstream, err := ParseCategoryAugmentation([]byte(`{
		"ruleOrder": ["category"],
		"ruleTokens": {"category": [{"token": "exist"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(g, ConvertOptions{
		Roots:         []string{"start_rule"},
		Augmentations: []*CategoryAugmentation{collideUpstream},
	}); err == nil {
		t.Fatal("Convert accepted augmentation token colliding with retained upstream production")
	}

	// Cross-augmentation collision: aug1 declares category rule cat_o,
	// aug2 declares cat_o as a token in category.
	aug1, err := ParseCategoryAugmentation([]byte(`{
		"ruleOrder": ["cat_o"],
		"ruleTokens": {"cat_o": [{"token": "TOK_X"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	aug2, err := ParseCategoryAugmentation([]byte(`{
		"ruleOrder": ["category"],
		"ruleTokens": {"category": [{"token": "cat_o"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(g, ConvertOptions{
		Roots:         []string{"start_rule"},
		Augmentations: []*CategoryAugmentation{aug1, aug2},
	}); err == nil {
		t.Fatal("Convert accepted cross-augmentation token colliding with synthesized category rule")
	}

	// Excluding the upstream production via SelectManifest removes the collision
	// so exist becomes an unambiguous external terminal.
	m, err := ParseSelectManifest([]byte(`{"roots":["start_rule"],"excludeRules":["exist"]}`))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Convert(g, ConvertOptions{
		Augmentations: []*CategoryAugmentation{collideUpstream},
		Manifest:      m,
	})
	if err != nil {
		t.Fatalf("Convert failed after excluding colliding upstream production: %v", err)
	}
	if !res.Report.Compilable || len(res.Report.ExternalTokens) != 1 || res.Report.ExternalTokens[0] != "exist" {
		t.Fatalf("expected exist as unambiguous external token after excludeRules, got report %+v", res.Report)
	}

	// Synthesized category rule colliding with an upstream %token, %term,
	// %left/%right/%nonassoc, %precedence, or Bison built-in terminal (error,
	// YYEOF, YYerror, YYUNDEF) must be rejected instead of shadowing the terminal.
	const termShadowY = `%token CATEGORY OTHER
%term TERM_TOK
%left PREC_TOK
%precedence PRECEDENCE_ONLY
%%
start_rule: CATEGORY | TERM_TOK | PREC_TOK | PRECEDENCE_ONLY | error ';' | missing_cat ;
%%
`
	tg, err := Parse(termShadowY)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"token-decl", `{"ruleOrder":["CATEGORY"],"ruleTokens":{"CATEGORY":[{"token":"OTHER"}]}}`},
		{"term-decl", `{"ruleOrder":["TERM_TOK"],"ruleTokens":{"TERM_TOK":[{"token":"OTHER"}]}}`},
		{"prec-decl", `{"ruleOrder":["PREC_TOK"],"ruleTokens":{"PREC_TOK":[{"token":"OTHER"}]}}`},
		{"precedence-decl", `{"ruleOrder":["PRECEDENCE_ONLY"],"ruleTokens":{"PRECEDENCE_ONLY":[{"token":"OTHER"}]}}`},
		{"builtin-error", `{"ruleOrder":["error"],"ruleTokens":{"error":[{"token":"OTHER"}]}}`},
		{"builtin-yyeof", `{"ruleOrder":["YYEOF"],"ruleTokens":{"YYEOF":[{"token":"OTHER"}]}}`},
	} {
		t.Run("shadow-"+tc.name, func(t *testing.T) {
			augShadow, err := ParseCategoryAugmentation([]byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Convert(tg, ConvertOptions{
				Roots:         []string{"start_rule"},
				Augmentations: []*CategoryAugmentation{augShadow},
			}); err == nil {
				t.Fatalf("Convert accepted synthesized category rule shadowing upstream terminal (%s)", tc.name)
			}
		})
	}
	// Synthesizing a genuinely missing category production still succeeds.
	validSynth, err := ParseCategoryAugmentation([]byte(`{"ruleOrder":["missing_cat"],"ruleTokens":{"missing_cat":[{"token":"OTHER"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	sres, err := Convert(tg, ConvertOptions{
		Roots:         []string{"start_rule"},
		Augmentations: []*CategoryAugmentation{validSynth},
	})
	if err != nil {
		t.Fatalf("Convert failed for valid synthesized missing category production: %v", err)
	}
	if !sres.Report.Compilable || !strings.Contains(sres.Prosa, "node missing_cat = OTHER") {
		t.Fatalf("expected valid synthesized missing_cat rule, got compilable=%v prosa:\n%s", sres.Report.Compilable, sres.Prosa)
	}

	// %precedence treats adjacent quoted strings as separate terminals, never as
	// aliases for the preceding named terminal.
	t.Run("precedence-standalone-quoted-rejected", func(t *testing.T) {
		const standaloneQuoted = `%precedence CAT "<="
%%
start_rule: CAT | "<=" ;
%%
`
		if _, err := Parse(standaloneQuoted); err == nil {
			t.Fatalf("Parse accepted standalone quoted terminal in %%precedence without a %%token alias")
		}
	})
	t.Run("precedence-before-token-alias-distinct-terminals", func(t *testing.T) {
		const laterAlias = `%precedence CAT "<="
%token LTE "<="
%%
start_rule: CAT | LTE ;
%%
`
		lg, err := Parse(laterAlias)
		if err != nil {
			t.Fatalf("Parse failed for %%precedence followed by %%token alias: %v", err)
		}
		lres, err := Convert(lg, ConvertOptions{Roots: []string{"start_rule"}})
		if err != nil {
			t.Fatalf("Convert failed for %%precedence followed by %%token alias: %v", err)
		}
		if !lres.Report.Compilable || !strings.Contains(lres.Prosa, "CAT") || !strings.Contains(lres.Prosa, "| LTE") || len(lres.Report.ExternalTokens) != 2 {
			t.Fatalf("expected distinct CAT and LTE terminals, got compilable=%v externalTokens=%v prosa:\n%s",
				lres.Report.Compilable, lres.Report.ExternalTokens, lres.Prosa)
		}
		// CAT from %precedence is still protected from augmentation shadowing.
		augCat, err := ParseCategoryAugmentation([]byte(`{"ruleOrder":["CAT"],"ruleTokens":{"CAT":[{"token":"LTE"}]}}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Convert(lg, ConvertOptions{Roots: []string{"start_rule"}, Augmentations: []*CategoryAugmentation{augCat}}); err == nil {
			t.Fatalf("Convert accepted augmentation shadowing %%precedence terminal CAT")
		}
	})
}
