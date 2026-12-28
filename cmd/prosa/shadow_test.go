package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeShadowFile(t *testing.T, dir, name, contents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkWarnings(t *testing.T, path string, args ...string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stderr := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = stderr }()
	if err := run(append([]string{"check", "-in", path}, args...)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func TestCheckShadowedImportedAlternatives(t *testing.T) {
	dir := t.TempDir()
	reusable := writeShadowFile(t, dir, "reusable.prosa", strings.Join([]string{
		"token Name = [a-z]+",
		"node Statement = {",
		"  Name \"=\" Name",
		"  | Name \"(\" \")\"",
		"}", "",
	}, "\r\n"))
	path := writeShadowFile(t, dir, "entry.prosa",
		"language Actions\nimport \"./reusable\" as grammar\nroot Main = grammar.Statement\nnode Other = \".\"\n")

	warning := checkWarnings(t, path)
	for _, want := range []string{
		reusable + ":4:5: warning: alternative 2 of Statement",
		"alternative 1 at " + reusable + ":3:3",
		"first lookahead of 1 token",
		"Witness: \"a()\"",
		"Name (\"=\" Name | \"(\" \")\")",
	} {
		if !strings.Contains(warning, want) {
			t.Errorf("missing %q from %q", want, warning)
		}
	}
	for i := 0; i < 3; i++ {
		if again := checkWarnings(t, path); again != warning {
			t.Fatalf("diagnostic changed: %q then %q", warning, again)
		}
	}
	if warning := checkWarnings(t, path, "-entry-rule", "Other"); warning != "" {
		t.Fatalf("warning outside the selection: %s", warning)
	}
}

func TestCheckShadowingControls(t *testing.T) {
	const directory = "../../gogen/testdata/recognition"
	document := filepath.Join(directory, "document.prosa")
	choices := filepath.Join(directory, "choices.prosa")
	dir := t.TempDir()
	factored := writeShadowFile(t, dir, "factored.prosa",
		"token Name = [a-z]+\nnode Statement = Name (\"=\" Name | \"(\" \")\")\n")
	host := writeShadowFile(t, dir, "host.prosa",
		"node Statement = \"a\" \"=\" \"b\" | \"a\" \"(\" \")\"\n")
	guarded := writeShadowFile(t, dir, "guarded.prosa",
		"node Statement = \"a\" Gate \"=\" \"b\" | \"a\" \"(\" \")\"\n")
	overlap := writeShadowFile(t, dir, "overlap.prosa",
		"language Actions\ntoken Catch = \"a()\"\ntoken Name = [a-z]+\nroot Statement = Name \"=\" Name | Name \"(\" \")\"\n")
	for _, test := range []struct {
		name, path, selectRule, policy, bindings string
	}{
		{name: "corpus longest", path: choices, selectRule: "Statement", policy: "longest"},
		{name: "corpus shared suffix", path: choices, selectRule: "SharedSuffix"},
		{name: "corpus document", path: document, selectRule: "Document"},
		{name: "factored", path: factored, selectRule: "Statement"},
		{name: "default budget two", path: host, selectRule: "Statement", bindings: `{"defaultRules":{"lookahead":2}}`},
		{name: "rule budget two", path: host, selectRule: "Statement", bindings: `{"rules":{"Statement":{"lookahead":2}}}`},
		{name: "rule longest", path: host, selectRule: "Statement", bindings: `{"rules":{"Statement":{"choicePolicy":"longest"}}}`},
		{name: "unbounded", path: host, selectRule: "Statement", bindings: `{"defaultRules":{"unboundedLookahead":true}}`},
		{name: "opaque host operand", path: guarded, selectRule: "Statement", bindings: `{"defaultRules":{},"operands":{"Gate":{"kind":"node","rule":"p.At(p.Word(\"=\"))"}}}`},
		{name: "opaque host guard", path: host, selectRule: "Statement", bindings: `{"rules":{"Statement":{"guard":"allow"}}}`},
		{name: "lexical priority invalidates witness", path: overlap},
	} {
		t.Run(test.name, func(t *testing.T) {
			var args []string
			if test.selectRule != "" {
				args = append(args, "-select", test.selectRule)
			}
			if test.policy != "" {
				args = append(args, "-choice-policy", test.policy)
			}
			if test.bindings != "" {
				bindings := writeShadowFile(t, t.TempDir(), "bindings.json", test.bindings)
				args = append(args, "-bindings", bindings)
			}
			if warning := checkWarnings(t, test.path, args...); warning != "" {
				t.Fatalf("unexpected diagnostic: %s", warning)
			}
		})
	}
	warning := checkWarnings(t, choices, "-select", "Statement")
	if !strings.Contains(warning, "Witness: \"a()\"") {
		t.Fatalf("missing witness for the corpus call: %s", warning)
	}
	bindings := writeShadowFile(t, dir, "bindings.json",
		`{"defaultRules":{"lookahead":2},"rules":{"Statement":{"lookahead":1}}}`)
	warning = checkWarnings(t, host, "-select", "Statement", "-bindings", bindings)
	if !strings.Contains(warning, "Witness: tokens [\"a\" \"(\" \")\"]") {
		t.Fatalf("missing host witness with rule override: %s", warning)
	}
}

func TestCheckShadowingRespectsScannerAndFactorsFullPrefix(t *testing.T) {
	dir := t.TempDir()
	path := writeShadowFile(t, dir, "entry.prosa", `language Actions
token Name = [a-z]+
skip Gap = " "+
root Statement = Name Name "=" Name | Name Name "(" ")"
`)
	warning := checkWarnings(t, path)
	for _, want := range []string{`Witness: "a a ( )"`, `Name Name ("=" Name | "(" ")")`} {
		if !strings.Contains(warning, want) {
			t.Errorf("missing %q from %q", want, warning)
		}
	}
}

func TestCheckShadowingInsideExactRepetition(t *testing.T) {
	for _, count := range []string{"0", "00", "1"} {
		t.Run(count, func(t *testing.T) {
			source := `language Sample
root Example = ("a" "b" | "a" "c"){` + count + `} "d"
`
			path := writeShadowFile(t, t.TempDir(), "entry.prosa", source)
			warning := checkWarnings(t, path)
			if count == "1" {
				if !strings.Contains(warning, `Witness: "ac"`) {
					t.Fatalf("missing warning for a live choice: %q", warning)
				}
			} else if warning != "" {
				t.Fatalf("warning inside an erased repetition: %q", warning)
			}
		})
	}
}
