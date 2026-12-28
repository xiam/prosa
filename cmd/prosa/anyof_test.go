package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_AnyofCheckAndRefusals(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. prosa check accepts the example grammars.
	ex1 := writeFile("ex1.prosa", `language Telescope
class Letter = a-z | A-Z
token Word = Letter+
skip Space = " "+
node Pron = "I"
node Det = "the"
node Noun = "man" | "telescope"
node Verb = "saw"
node Prep = "with"
node PP = Prep->prep NP->np
node NPcore = Det->det Noun->noun | Pron->pron
anyof NP = NPcore->head PP->pp | NPcore->head
anyof VP = Verb->verb NP->obj PP->pp | Verb->verb NP->obj
root S = NP->subj VP->vp "."
`)
	if err := run([]string{"check", "-in", ex1}); err != nil {
		t.Fatalf("prosa check ex1 failed: %v", err)
	}
	if err := run([]string{"check", "-in", ex1, "-choice-policy", "longest"}); err != nil {
		t.Fatalf("prosa check ex1 (longest) failed: %v", err)
	}

	// 2. Refusal 1: under a longest choice.
	underLongest := writeFile("longest.prosa", `language L
token A = "a"
anyof Choice = A | A A
node Wrap = Choice
root R = Wrap | "b"
`)
	out := filepath.Join(dir, "out.go")
	for _, args := range [][]string{
		{"check", "-in", underLongest, "-choice-policy", "longest"},
		{"generate-go", "-in", underLongest, "-out", out, "-package", "l", "-choice-policy", "longest"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "longest choice") {
			t.Fatalf("expected longest choice refusal for %v, got %v", args, err)
		}
	}

	// 3. Host generation (-bindings) accepts anyof when its binding gives slot
	// and kind, through rules and through defaultRules, and refuses a
	// transparent binding at the declaration.
	hostFrag := writeFile("host.prosa", `anyof Choice = A | A A
node Wrap = Choice | "b"
node Entry = Wrap
`)
	hostBindings := func(name, rest string) string {
		return writeFile(name, `{"operands":{"A":{"kind":"token","rule":"p.Tok(p.Word(\"a\"))"}}`+rest+`}`)
	}
	for name, rest := range map[string]string{
		"defaults.json": `,"defaultRules":{}`,
		"rules.json":    `,"rules":{"Choice":{"slot":"\"choice\"","kind":"\"choice\""},"Wrap":{},"Entry":{"slot":"\"entry\"","kind":"\"entry\""}}`,
	} {
		path := hostBindings(name, rest)
		if err := run([]string{"check", "-in", hostFrag, "-select", "Entry", "-bindings", path}); err != nil {
			t.Fatalf("check with %s: %v", name, err)
		}
		if err := run([]string{"generate-go", "-in", hostFrag, "-out", out, "-package", "h", "-select", "Entry", "-bindings", path}); err != nil {
			t.Fatalf("generate-go with %s: %v", name, err)
		}
		code, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(code), "p.Choose(p.ChoiceSpec{Policy: p.All, Slot: ") {
			t.Fatalf("generate-go with %s emitted no All choice:\n%s", name, code)
		}
	}
	for name, rest := range map[string]string{
		"transparent_rule.json":    `,"defaultRules":{},"rules":{"Choice":{}}`,
		"transparent_default.json": `,"defaultRules":{"transparent":true}`,
	} {
		path := hostBindings(name, rest)
		for _, args := range [][]string{
			{"check", "-in", hostFrag, "-select", "Entry", "-bindings", path},
			{"generate-go", "-in", hostFrag, "-out", out, "-package", "h", "-select", "Entry", "-bindings", path},
		} {
			if err := run(args); err == nil || !strings.Contains(err.Error(), "host.prosa:1") || !strings.Contains(err.Error(), "anyof declaration Choice requires a host rule binding with slot and kind") {
				t.Fatalf("expected transparent anyof refusal for %v, got %v", args, err)
			}
		}
	}

	// Refusal 1 with -bindings: a longest choice from -choice-policy,
	// defaultRules.choicePolicy, or a per-rule choicePolicy.
	defaults := hostBindings("defaults.json", `,"defaultRules":{}`)
	for _, args := range [][]string{
		{"check", "-in", hostFrag, "-select", "Entry", "-bindings", defaults, "-choice-policy", "longest"},
		{"generate-go", "-in", hostFrag, "-out", out, "-package", "h", "-select", "Entry", "-bindings", hostBindings("default_longest.json", `,"defaultRules":{"choicePolicy":"longest"}`)},
		{"generate-go", "-in", hostFrag, "-out", out, "-package", "h", "-select", "Entry", "-bindings", hostBindings("rule_longest.json", `,"defaultRules":{},"rules":{"Wrap":{"choicePolicy":"longest"}}`)},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "longest choice in Wrap") {
			t.Fatalf("expected longest choice refusal for %v, got %v", args, err)
		}
	}

	// Refusals 3 and 4 with -bindings: expr reference and entry rule.
	hostExpr := writeFile("host_expr.prosa", `anyof Choice = A | A A
expr Exp = atom Choice
`)
	if err := run([]string{"check", "-in", hostExpr, "-select", "Exp", "-bindings", defaults}); err == nil || !strings.Contains(err.Error(), "expected token node expr root reference") {
		t.Fatalf("expected expr refusal with bindings, got %v", err)
	}
	for _, args := range [][]string{
		{"check", "-in", hostFrag, "-select", "Choice", "-bindings", defaults},
		{"generate-go", "-in", hostFrag, "-out", out, "-package", "h", "-select", "Choice", "-bindings", defaults},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "cannot be the entry rule") {
			t.Fatalf("expected entry rule refusal for %v, got %v", args, err)
		}
	}

	// 4. Refusal 3: expr atom or operator refers to an anyof rule.
	exprRef := writeFile("expr.prosa", `language E
token A = "a"
anyof Choice = A | A A
expr Exp = atom Choice
root R = Exp
`)
	for _, args := range [][]string{
		{"check", "-in", exprRef},
		{"generate-go", "-in", exprRef, "-out", out, "-package", "e"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "expected token node expr root reference") {
			t.Fatalf("expected expr refusal for %v, got %v", args, err)
		}
	}

	// 5. Refusal 4: entry rule (-entry-rule and -select) refuses anyof, accepts wrapper.
	rooted := writeFile("rooted.prosa", `language R
token A = "a"
anyof Choice = A | A A
node Wrap = Choice
root File = Wrap
`)
	for _, args := range [][]string{
		{"check", "-in", rooted, "-entry-rule", "Choice"},
		{"generate-go", "-in", rooted, "-out", out, "-package", "r", "-entry-rule", "Choice"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "cannot be the entry rule") {
			t.Fatalf("expected -entry-rule refusal for %v, got %v", args, err)
		}
	}
	if err := run([]string{"check", "-in", rooted, "-entry-rule", "Wrap"}); err != nil {
		t.Fatalf("expected -entry-rule Wrap to succeed, got %v", err)
	}

	rootless := writeFile("rootless.prosa", `token A = "a"
anyof Choice = A | A A
node Wrap = Choice
`)
	for _, args := range [][]string{
		{"check", "-in", rootless, "-select", "Choice"},
		{"generate-go", "-in", rootless, "-out", out, "-package", "r", "-select", "Choice"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "cannot be the entry rule") {
			t.Fatalf("expected -select refusal for %v, got %v", args, err)
		}
	}
	if err := run([]string{"check", "-in", rootless, "-select", "Wrap"}); err != nil {
		t.Fatalf("expected -select Wrap to succeed, got %v", err)
	}

	// 6. Zero-count reference to anyof under longest is allowed.
	zeroLongest := writeFile("zero_longest.prosa", `language ZL
anyof Pick = "a" | "b"
root R = Pick{0} "a" | "b"
`)
	if err := run([]string{"check", "-in", zeroLongest, "-choice-policy", "longest"}); err != nil {
		t.Fatalf("expected zero-count anyof under longest to pass check, got %v", err)
	}
	if err := run([]string{"generate-go", "-in", zeroLongest, "-out", out, "-package", "zl", "-choice-policy", "longest"}); err != nil {
		t.Fatalf("expected zero-count anyof under longest to pass generate-go, got %v", err)
	}
}
