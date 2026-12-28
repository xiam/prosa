package recognitionoracle

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestReferenceResourceLimitsAndSeededDisagreement(t *testing.T) {
	const grammarPath = "testdata/seed.prosa"
	const adequate = 100
	normal := fixture{ID: "adequate-budget", Input: "a"}
	limited := fixture{ID: "runtime-step-limit", Input: normal.Input, Steps: 1}
	s := suite{id: "limits", path: grammarPath, cfg: first("Entry"), cases: []fixture{normal, limited}}
	prog := compileGrammar(t, s.path, s.cfg.Entry, nil)
	ref, err := prepare(prog, s.cfg)
	if err != nil {
		t.Fatal(err)
	}

	dir := generatedWorkspace(t)
	installGenerated(t, dir, s, prog)
	runGenerated(t, dir)
	actual := readObservations(t, dir, s)
	check := comparison{Grammar: readFile(t, s.path), Fixture: normal, Settings: s.cfg, Fuel: adequate}
	baseline := observation{
		Status: "accept",
		Tree:   &tree{slice: slice{Kind: "Entry", Text: "a", Bytes: [2]int{0, 1}}},
	}
	parsed, err := ref.evaluate(normal.Input, adequate)
	oracleControl := oracleObservation(parsed, err)
	if err := check.compare(baseline, oracleControl); err != nil {
		t.Fatal(err)
	}
	if err := check.compare(baseline, actual[normal.ID]); err != nil {
		t.Fatal(err)
	}

	t.Run("oracle-fuel-only", func(t *testing.T) {
		fuelCheck := check
		fuelCheck.Fuel = 0
		parsed, err := ref.evaluate(normal.Input, fuelCheck.Fuel)
		result := oracleObservation(parsed, err)
		if result.Status != "fuel-exhausted" || result.Tree != nil {
			t.Fatalf("want oracle exhaustion, got %+v", result)
		}
		if err := fuelCheck.compare(result, actual[normal.ID]); !errors.Is(err, errInconclusive) {
			t.Fatalf("want an inconclusive comparison, got %v", err)
		}
	})

	t.Run("runtime-steps-only", func(t *testing.T) {
		runtimeCheck := comparison{Grammar: check.Grammar, Fixture: limited, Settings: s.cfg, Fuel: adequate}
		got := actual[limited.ID]
		if got.Status != "runtime-limit" || got.Tree != nil {
			t.Fatalf("want runtime exhaustion, got %+v", got)
		}
		if err := runtimeCheck.compare(oracleControl, got); !errors.Is(err, errInconclusive) {
			t.Fatalf("want an inconclusive comparison, got %v", err)
		}
		if err := runtimeCheck.compare(observation{Status: "fuel-exhausted"}, got); !errors.Is(err, errInconclusive) {
			t.Fatalf("two exhausted executions must still be inconclusive, got %v", err)
		}
	})

	t.Run("seeded-disagreement", func(t *testing.T) {
		seed := *actual[normal.ID].Tree
		seed.Bytes[1] = 0
		seed.Text = ""
		err := check.compare(oracleControl, observation{Status: "accept", Tree: &seed})
		if err == nil {
			t.Fatal("seeded one-byte disagreement was missed")
		}
		for _, want := range []string{
			"root or capture slices differ", "node Entry = \"a\"", "input: \"a\"",
			`"choicePolicy":"first","lookahead":1`, "oracle fuel=100, runtime steps=0",
			`"bytes":[0,1]`, `"bytes":[0,0]`,
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("missing %q from disagreement report:\n%v", want, err)
			}
		}
		t.Log(err)
	})
}

func TestReferenceUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name     string
		grammar  string
		cfg      settings
		external map[string]string
		reason   string
	}{
		{
			name: "skip", grammar: "skip Space = \" \"+\nnode Entry = \"a\"",
			cfg: first("Entry"), reason: "skip Space",
		},
		{
			name: "unicode-class", grammar: "token Letter = [\\p{L}]\nnode Entry = Letter",
			cfg: first("Entry"), reason: "class unicode-class",
		},
		{
			name: "recursion", grammar: "node Entry = \"a\" Entry | \"b\"",
			cfg: first("Entry"), reason: "node calls (including recursion)",
		},
		{
			name: "host", grammar: "node Entry = Operand",
			cfg: first("Entry"), external: map[string]string{"Operand": "token"}, reason: "host callback Operand",
		},
		{
			name: "unbounded-node-repetition", grammar: "node Entry = \"a\"+",
			cfg: first("Entry"), reason: "node one-or-more",
		},
		{
			name: "compound-capture", grammar: "node Entry = (\"a\" \"b\")->pair",
			cfg: first("Entry"), reason: "must bind a single token",
		},
		{
			name:    "nested-lexical-count",
			grammar: "token Item = ([a]{32}){32}\nnode Entry = Item->item",
			cfg:     first("Entry"), reason: "nested lexical exact count exceeds a product of 1000",
		},
		{
			name: "unsupported-policy", grammar: "node Entry = \"a\"",
			cfg: settings{Entry: "Entry", ChoicePolicy: "all"}, reason: "choice policy",
		},
		{
			name: "lookahead-override", grammar: "node Entry = \"a\"",
			cfg: settings{Entry: "Entry", ChoicePolicy: "first"}, reason: "default one-token budget",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fixture.prosa")
			writeFile(t, path, []byte(tc.grammar+"\n"))
			prog := compileGrammar(t, path, tc.cfg.Entry, tc.external)
			_, err := prepare(prog, tc.cfg)
			if !errors.Is(err, errUnsupported) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want unsupported %q, got %v", tc.reason, err)
			}
		})
	}
}

func TestReferenceUnsupportedSettings(t *testing.T) {
	for _, key := range []string{"recovery", "bindings", "unboundedLookahead", "perRulePolicy"} {
		t.Run(key, func(t *testing.T) {
			data := `{"entry":"Entry","choicePolicy":"first","lookahead":1,"` + key + `":true}`
			var cfg settings
			err := json.Unmarshal([]byte(data), &cfg)
			if !errors.Is(err, errUnsupported) || !strings.Contains(err.Error(), key) {
				t.Fatalf("want unsupported %s, got %v", key, err)
			}
		})
	}
}
