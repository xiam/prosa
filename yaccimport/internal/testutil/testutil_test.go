package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunGeneratedGoTestDisablesWorkspaceOnlyForChild(t *testing.T) {
	t.Helper()
	workspace := filepath.Join(t.TempDir(), "go.work")
	moduleRoot := findModuleRoot(t)
	if err := os.WriteFile(workspace, []byte("go 1.23.0\n\nuse "+moduleRoot+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", workspace)
	t.Setenv("PROSA_TESTUTIL_SENTINEL", "preserved")

	RunGeneratedGoTest(t, "workspacefixture", `node Counts = "x"`, "Counts", []byte(`{}`), `package workspacefixture

import "testing"

func TestGeneratedPackage(t *testing.T) {}
`)

	if got := os.Getenv("GOWORK"); got != workspace {
		t.Fatalf("parent GOWORK changed: got %q, want %q", got, workspace)
	}
	if got := os.Getenv("PROSA_TESTUTIL_SENTINEL"); got != "preserved" {
		t.Fatalf("parent environment changed: got %q, want preserved", got)
	}
}
