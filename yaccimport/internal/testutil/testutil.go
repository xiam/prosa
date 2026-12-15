// Package testutil provides shared, cycle-free generated-Go parser test
// helpers for yaccimport and its dialect subpackages.
package testutil

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func findModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod walking upward from %s", dir)
		}
		dir = parent
	}
}

// RunGeneratedGoTest compiles prosaSrc for root using caller-supplied host
// bindings JSON, generates Go parser code into a temporary module wired to the
// repository root, and executes testGoSrc with `go test`.
func RunGeneratedGoTest(t *testing.T, pkg, prosaSrc, root string, bindingsJSON []byte, testGoSrc string) {
	t.Helper()
	dir := t.TempDir()
	prosaPath := filepath.Join(dir, "grammar.prosa")
	if err := os.WriteFile(prosaPath, []byte(prosaSrc), 0600); err != nil {
		t.Fatal(err)
	}
	bindings, err := gogen.ReadBindings(bytes.NewReader(bindingsJSON))
	if err != nil {
		t.Fatalf("ReadBindings failed: %v", err)
	}
	if bindings.DefaultRules == nil {
		bindings.DefaultRules = &gogen.DefaultRules{}
	}
	prog, err := fragments.CompileFragment(prosaPath, root, bindings.External())
	if err != nil {
		t.Fatalf("CompileFragment failed: %v\n%s", err, prosaSrc)
	}
	code, err := gogen.Generate(prog, gogen.Options{
		Package:      pkg,
		EntryRule:    root,
		Bindings:     bindings,
		ChoicePolicy: "longest",
	})
	if err != nil {
		t.Fatalf("gogen.Generate failed: %v\n%s", err, prosaSrc)
	}

	modRoot := findModuleRoot(t)
	runDir := filepath.Join(dir, "runpkg")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	goMod := fmt.Sprintf("module %s\n\ngo 1.23\n\nrequire (\n\tgithub.com/xiam/bytescan v0.7.0\n\tgithub.com/xiam/leafkit v0.1.1\n\tgithub.com/xiam/prosa v0.0.0\n)\n\nreplace github.com/xiam/prosa => %s\n", pkg, modRoot)
	if err := os.WriteFile(filepath.Join(runDir, "go.mod"), []byte(goMod), 0600); err != nil {
		t.Fatal(err)
	}
	if sumBytes, err := os.ReadFile(filepath.Join(modRoot, "go.sum")); err == nil {
		_ = os.WriteFile(filepath.Join(runDir, "go.sum"), sumBytes, 0600)
	}
	if err := os.WriteFile(filepath.Join(runDir, "parser_gen.go"), code, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "parser_test.go"), []byte(testGoSrc), 0600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-v", "-count=1", ".")
	cmd.Dir = runDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated Go test failed: %v\n--- output ---\n%s", err, out)
	}
}

// VerifyGeneratedTokenRecognition compiles prosaPath for root using caller-
// supplied host bindings JSON, generates Go code, and asserts every token
// sequence in accept passes while every sequence in reject fails.
func VerifyGeneratedTokenRecognition(t *testing.T, prosaPath, root string, bindingsJSON []byte, accept, reject [][]string) {
	t.Helper()
	b, err := gogen.ReadBindings(bytes.NewReader(bindingsJSON))
	if err != nil {
		t.Fatalf("ReadBindings(%s): %v", root, err)
	}
	b.DefaultRules = nil
	if b.Rules == nil {
		b.Rules = map[string]gogen.RuleBinding{}
	}
	prog, err := fragments.CompileFragment(prosaPath, root, b.External())
	if err != nil {
		t.Fatalf("CompileFragment(%s): %v", root, err)
	}
	for _, d := range prog.ValidationDeclarations {
		if d.Kind == "node" || d.Kind == "root" {
			b.Rules[d.Name] = gogen.RuleBinding{}
		}
	}
	code, err := gogen.Generate(prog, gogen.Options{Package: "recog", Bindings: b, ChoicePolicy: "longest"})
	if err != nil {
		t.Fatalf("gogen.Generate(%s): %v", root, err)
	}

	modRoot := findModuleRoot(t)
	dir := t.TempDir()
	mod, err := os.ReadFile(filepath.Join(modRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(strings.Replace(string(mod), "module github.com/xiam/prosa", "module fixture", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(modRoot, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules.go"), code, 0600); err != nil {
		t.Fatal(err)
	}
	var tb strings.Builder
	fmt.Fprintf(&tb, `package recog

import (
	"fmt"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type node struct{ env tree.Envelope }
func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(int) (tree.Node, bool) { return nil, false }

type tokSrc struct{ toks []p.Token }
func (s *tokSrc) Begin() (tree.SourceID, p.Mark) { return "test", p.Mark{} }
func (*tokSrc) DiscardBefore(int) {}
func (s *tokSrc) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s.toks) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s.toks)}}, nil
	}
	tok := s.toks[m.Byte]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 1}}, nil
}

func runStream(t *testing.T, kinds []string) error {
	t.Helper()
	toks := make([]p.Token, len(kinds))
	for i, k := range kinds {
		toks[i] = p.Token{Kind: p.TokenKind(k), Text: k, Span: tree.Span{Source: "test", Start: i, End: i + 1}}
	}
	builders := p.Builders[*node]{
		Node:  func(b p.Build[*node]) (*node, error) { return &node{tree.NewEnvelope(b.Kind, b.Span)}, nil },
		File:  func(sp tree.Span, _ []*node, _ []p.Trivia) (*node, error) { return &node{tree.NewEnvelope("$file", sp)}, nil },
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse: %%v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: map[string]p.Rule{"entry": Prosa%s()}}, builders, p.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = engine.Start(&tokSrc{toks}, "").Run()
	return err
}

func TestRecognition(t *testing.T) {
`, root)
	for _, seq := range accept {
		fmt.Fprintf(&tb, "\tif err := runStream(t, %#v); err != nil { t.Fatalf(\"rejected valid %%v: %%v\", %#v, err) }\n", seq, seq)
	}
	for _, seq := range reject {
		fmt.Fprintf(&tb, "\tif err := runStream(t, %#v); err == nil { t.Fatalf(\"accepted invalid %%v\", %#v) }\n", seq, seq)
	}
	tb.WriteString("}\n")
	if err := os.WriteFile(filepath.Join(dir, "recog_test.go"), []byte(tb.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-mod=readonly", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated recognition test failed: %v\n%s", err, out)
	}
}
