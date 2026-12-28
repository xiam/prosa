package gogen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPortableRecognitionCorpus(t *testing.T) {
	const dir = "testdata/recognition"
	var corpus struct {
		Version        int    `json:"version"`
		UnicodeVersion string `json:"unicodeVersion"`
		Suites         []struct {
			ID       string `json:"id"`
			Grammar  string `json:"grammar"`
			Settings struct {
				Entry        string `json:"entry"`
				ChoicePolicy string `json:"choicePolicy"`
				Lookahead    *int   `json:"lookahead"`
			} `json:"settings"`
			Cases json.RawMessage `json:"cases"`
		} `json:"suites"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Version != 1 || corpus.UnicodeVersion == "" || len(corpus.Suites) == 0 {
		t.Fatal("expected version 1, a Unicode version and at least one suite")
	}
	reader, err := os.ReadFile(filepath.Join(dir, "reader_test.go.txt"))
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{}
	for _, suite := range corpus.Suites {
		t.Run(suite.ID, func(t *testing.T) {
			if suite.ID == "" || filepath.Base(suite.ID) != suite.ID || suite.ID == "." || suite.ID == ".." {
				t.Fatalf("invalid suite ID %q", suite.ID)
			}
			path := filepath.Join(suite.ID, "parser.go")
			if _, exists := files[path]; exists {
				t.Fatal("duplicate suite ID")
			}
			switch suite.Settings.ChoicePolicy {
			case "first":
				if suite.Settings.Lookahead == nil || *suite.Settings.Lookahead != 1 {
					t.Fatal("standalone first requires effective lookahead 1")
				}
			case "longest":
				if suite.Settings.Lookahead != nil {
					t.Fatal("longest requires null lookahead")
				}
			default:
				t.Fatalf("unsupported choice policy %q", suite.Settings.ChoicePolicy)
			}
			if suite.Settings.Entry == "" {
				t.Fatal("missing entry")
			}
			program := compile(t, filepath.Join(dir, suite.Grammar), suite.Settings.Entry, nil)
			files[path] = string(emit(t, program, Options{
				Package:      "generated",
				ChoicePolicy: suite.Settings.ChoicePolicy,
			}))
			payload, err := json.Marshal(struct {
				UnicodeVersion string          `json:"unicodeVersion"`
				Cases          json.RawMessage `json:"cases"`
			}{corpus.UnicodeVersion, suite.Cases})
			if err != nil {
				t.Fatal(err)
			}
			files[filepath.Join(suite.ID, "reader_test.go")] = string(reader)
			files[filepath.Join(suite.ID, "cases.json")] = string(payload)
		})
	}
	if !t.Failed() {
		runGenerated(t, files)
	}
}
