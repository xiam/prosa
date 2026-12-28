package fragments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, file, src string) string {
	t.Helper()
	p := filepath.Join(dir, file)
	if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(src), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestLink(t *testing.T) {
	dir := t.TempDir()
	source := put(t, dir, "main.prosa", `language Example
version 1.2.3
import "left"
import "right.prosa" as r
token Always = "0"
root Main = { left.Count->r | r.Count->left // comment
 | "r.Count" }
`)
	put(t, dir, "shared.prosa", `class Digit = 0-9
class Numeric = @Digit
pattern Number = [@Numeric]+
`)
	put(t, dir, "left/root.prosa", `import "../shared"
token D = shared.Number
node Count = D
node Dead = "unused"
token Idle = "unused"
`)
	put(t, dir, "right.prosa", `import "shared"
token D = shared.Number
node Count = D
`)
	p, e := Link(source, nil)
	if e != nil {
		t.Fatal(e)
	}
	expected := `language Example
version 1.2.3
token Always = "0"
root Main = Count->r | Count_2->left | "r.Count"
token D = Number
node Count = D
class Digit = 0-9
class Numeric = @Digit
pattern Number = [@Numeric]+
token D_2 = Number
node Count_2 = D_2
`
	if p.Source() != expected {
		t.Fatalf("linked source:\n%s", p.Source())
	}
	d := p.Declarations[len(p.Declarations)-1]
	if d.File != filepath.Join(dir, "right.prosa") || d.Name != "Count" || d.Line != 3 {
		t.Fatal(d)
	}
	p2, e := Link(put(t, dir, "flat.prosa", p.Source()), nil)
	if e != nil || p2.Source() != expected {
		t.Fatal("flattened round trip", e)
	}
}
func TestInvalid(t *testing.T) {
	for _, tc := range []struct{ fragment, body, want string }{
		{"import \"main\"", "\"ok\"", "cycle"},
		{"root Bad = \"x\"", "\"ok\"", "root"},
		{"language Bad", "\"ok\"", "metadata"},
		{"class C = z-a", "\"ok\"", "descending"},
		{"node Dead = Missing", "\"ok\"", "Missing"},
		{"class D = 0-9", "lib.D", "expected token node anyof expr root"},
		{"", "lib.Missing", "Missing"},
		{"import \"nested\"", "lib.nested.T", "nested"},
		{"node N = \"x\"", "lib.N->lib.N", "unexpected"},
		{"node N = \"x\"", "(lib.N", "expected"},
		{"node N = \"x\"", "lib.N |", "empty expression"},
		{"node N = \"x\"", "{ \"unfinished\nstring\" }", "unterminated"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, "nested.prosa", `token T = "t"`)
			put(t, dir, "lib.prosa", tc.fragment)
			entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\nroot Main = "+tc.body)
			_, e := Link(entry, nil)
			if e == nil || !strings.Contains(e.Error(), tc.want) {
				t.Fatalf("wanted %q, got %v", tc.want, e)
			}
		})
	}
}
func TestCandidates(t *testing.T) {
	dir := t.TempDir()
	entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\nroot Main = \"x\"")
	for i := 0; i < 2; i++ {
		_, e := Link(entry, nil)
		if e == nil || !strings.Contains(e.Error(), "lib.prosa") || !strings.Contains(e.Error(), filepath.Join("lib", "root.prosa")) {
			t.Fatal(e)
		}
		put(t, dir, "lib.prosa", "")
		put(t, dir, "lib/root.prosa", "")
	}
}
func TestHostOperand(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "count.prosa", "node Count = Number")
	entry := put(t, dir, "main.prosa", "language Test\nimport \"count\"\nroot Top = count.Count")
	p, e := Link(entry, map[string]string{"Number": "token"})
	if e != nil || p.Declarations[1].Body != "Number" {
		t.Fatal(e)
	}
}

func TestImportTraversalAndSpacing(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "real/deep/marker", "")
	put(t, dir, "real/part.prosa", `token T = "right"`)
	put(t, dir, "part.prosa", `token T = "wrong"`)
	if err := os.Symlink("real/deep", filepath.Join(dir, "via")); err != nil {
		t.Fatal(err)
	}
	entry := put(t, dir, "main.prosa", `language Test
import"via/../part.prosa"as a
import "via/../part" as b
import "real/part" as c
root Main = a.T | b.T | c.T`)
	p, err := Link(entry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Declarations) != 2 || p.Declarations[0].Body != "T | T | T" || p.Declarations[1].Body != `"right"` {
		t.Fatal(p.Source())
	}
}

func TestFoldNameBoundary(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "lib.prosa", `pattern i = "q"`)
	for _, body := range []string{`lib.i"x"`, `lib.i[a-z]`} {
		entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\ntoken T = "+body+"\nroot Main = T")
		if _, e := Link(entry, nil); e == nil {
			t.Fatal(body)
		}
	}
	entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\ntoken T = lib.i \"x\" i\"y\"\nroot Main = T")
	p, e := Link(entry, nil)
	if e != nil {
		t.Fatal(e)
	}
	q, e := Link(put(t, dir, "flat.prosa", p.Source()), nil)
	if e != nil || q.Source() != p.Source() {
		t.Fatal(e)
	}
	entry = put(t, dir, "main.prosa", "language Test\ntoken T = Op\nroot Main = T")
	if _, e := Link(entry, map[string]string{"Op": "class pattern"}); e == nil {
		t.Fatal("accepted multiword kind")
	}
}

func TestEntryThroughLogicalWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	physical := filepath.Join(dir, "physical")
	entry := put(t, physical, "main.prosa", "language Test\nroot Main = \"x\"")
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(physical, alias); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("PWD", alias)
	p, err := Link("main.prosa", nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(entry)
	if err != nil || p.Declarations[0].File != want {
		t.Fatal(p.Declarations, err)
	}
}

func TestASCIILayout(t *testing.T) {
	dir := t.TempDir()
	for _, source := range []string{"language\u00a0Test\nroot Main = \"x\"", "language Test\n\u00a0root Main = \"x\"", "language Test\nroot Main = { \"x\"\u00a0}"} {
		if _, err := Link(put(t, dir, "main.prosa", source), nil); err == nil {
			t.Fatal("accepted non-ASCII layout")
		}
	}
}

func TestNonregularAndEmptyFragments(t *testing.T) {
	dir := t.TempDir()
	entry := put(t, dir, "main.prosa", "language Test\nimport \"lib.prosa\"\nroot Main = \"x\"")
	path := filepath.Join(dir, "lib.prosa")
	if err := os.Symlink(dir, path); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{entry, path} {
		if _, err := Link(src, nil); err == nil || !strings.Contains(err.Error(), "regular Prosa source file") {
			t.Fatal(err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "lib.prosa", "// no declarations\n")
	if _, err := Link(entry, nil); err != nil {
		t.Fatal(err)
	}
}

func TestBackendValidationScope(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "lib.prosa", "node Used = \"x\"\nnode Unused = \"z\"")
	entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\nnode Dead = lib.Used\nroot Main = \"y\"")
	p, e := Link(entry, nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(p.Declarations) != 1 || len(p.ValidationDeclarations) != 3 || p.ValidationDeclarations[2].Name != "Used" {
		t.Fatal(p)
	}
}

func TestUnresolvableSibling(t *testing.T) {
	for _, loop := range []string{"pkg", "pkg.prosa"} {
		t.Run(loop, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Symlink(loop, filepath.Join(dir, loop)); err != nil {
				t.Fatal(err)
			}
			file := "pkg.prosa"
			if loop == file {
				file = "pkg/root.prosa"
			}
			entry := put(t, dir, "main.prosa", "language Test\nimport \"pkg\"\nroot Main = pkg.T")
			if _, err := Link(entry, nil); err == nil || !strings.Contains(err.Error(), "pkg/root.prosa") || !strings.Contains(err.Error(), "pkg.prosa") {
				t.Fatal(err)
			}
			put(t, dir, file, `token T = "x"`)
			if _, err := Link(entry, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
