package yaccimport

import (
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var forbiddenNeutralitySubstrings = []string{"kwlist", "pg18", "postgres", "mysql", "python", "cpython", "pygram", "sqlite"}

func embeddedFieldIdent(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return embeddedFieldIdent(e.X)
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.IndexExpr:
		return embeddedFieldIdent(e.X)
	case *ast.IndexListExpr:
		return embeddedFieldIdent(e.X)
	default:
		return ""
	}
}

func checkGoFileNeutrality(path string, src any) ([]string, error) {
	fset := gotoken.NewFileSet()
	af, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil, err
	}
	var violations []string
	for _, imp := range af.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: unquote import %s: %w", path, imp.Path.Value, err)
		}
		if strings.Contains(p, "/dialect") {
			violations = append(violations, fmt.Sprintf("%s: toolchain package must not import dialect package %q", path, p))
		}
	}
	checkIdent := func(name string) {
		if !ast.IsExported(name) {
			return
		}
		low := strings.ToLower(name)
		for _, bad := range forbiddenNeutralitySubstrings {
			if strings.Contains(low, bad) {
				violations = append(violations, fmt.Sprintf("%s: exported identifier %q violates toolchain grammar neutrality (matched %q)", path, name, bad))
			}
		}
	}
	checkFieldList := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, f := range fields.List {
			if len(f.Names) == 0 {
				if emb := embeddedFieldIdent(f.Type); emb != "" {
					checkIdent(emb)
				}
				continue
			}
			for _, fn := range f.Names {
				checkIdent(fn.Name)
			}
		}
	}
	ast.Inspect(af, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			checkIdent(d.Name.Name)
		case *ast.TypeSpec:
			checkIdent(d.Name.Name)
		case *ast.ValueSpec:
			for _, vn := range d.Names {
				checkIdent(vn.Name)
			}
		case *ast.StructType:
			checkFieldList(d.Fields)
		case *ast.InterfaceType:
			checkFieldList(d.Methods)
		}
		return true
	})
	return violations, nil
}

func findToolchainRepoRoot(t *testing.T) string {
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

func checkTextFileNeutrality(path string, src []byte) []string {
	var violations []string
	low := strings.ToLower(string(src))
	for _, bad := range forbiddenNeutralitySubstrings {
		if strings.Contains(low, bad) {
			violations = append(violations, fmt.Sprintf("%s: template/runtime text violates toolchain grammar neutrality (matched %q)", path, bad))
		}
	}
	return violations
}

// TestCoreYaccimportNeutrality verifies whole-toolchain grammar neutrality:
//   - yaccimport/dialect/, pegimport/dialect/, and lemonimport/dialect/ directories do not exist;
//   - across every Go file recursively under cmd/, codegenir/, fragments/, gogen/,
//     rustgen/, scannerdfa/, yaccimport/, pegimport/, and lemonimport/: zero imports
//     containing "/dialect" and zero exported identifiers (including embedded exported
//     struct fields) containing dialect-specific names (kwlist, pg18, postgres, mysql,
//     python, cpython, pygram, sqlite);
//   - the maintained Rust runtime template rustgen/runtime.rs.txt contains zero
//     dialect-specific names.
func TestCoreYaccimportNeutrality(t *testing.T) {
	root := findToolchainRepoRoot(t)

	for _, rel := range []string{
		filepath.Join("yaccimport", "dialect"),
		filepath.Join("pegimport", "dialect"),
		filepath.Join("lemonimport", "dialect"),
	} {
		dialectDir := filepath.Join(root, rel)
		if _, err := os.Stat(dialectDir); !os.IsNotExist(err) {
			t.Fatalf("%s must not exist in neutral toolchain (stat err=%v)", rel, err)
		}
	}

	trees := []string{"cmd", "codegenir", "fragments", "gogen", "rustgen", "scannerdfa", "yaccimport", "pegimport", "lemonimport"}
	visited := make(map[string]int, len(trees))
	checked := 0
	for _, tree := range trees {
		base := filepath.Join(root, tree)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			checked++
			visited[tree]++
			violations, parseErr := checkGoFileNeutrality(path, nil)
			if parseErr != nil {
				t.Errorf("parse %s: %v", path, parseErr)
				return nil
			}
			for _, v := range violations {
				t.Error(v)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
		if visited[tree] == 0 {
			t.Fatalf("expected at least one .go file in %s/", tree)
		}
	}
	if checked == 0 {
		t.Fatal("expected toolchain .go files to inspect")
	}

	rustRuntimePath := filepath.Join(root, "rustgen", "runtime.rs.txt")
	rustRuntimeBytes, err := os.ReadFile(rustRuntimePath)
	if err != nil {
		t.Fatalf("read %s: %v", rustRuntimePath, err)
	}
	if len(rustRuntimeBytes) == 0 {
		t.Fatalf("expected non-empty %s", rustRuntimePath)
	}
	for _, v := range checkTextFileNeutrality(rustRuntimePath, rustRuntimeBytes) {
		t.Error(v)
	}
	t.Logf("neutrality guard visited %d Go files across %v plus rustgen/runtime.rs.txt (%d bytes)", checked, trees, len(rustRuntimeBytes))
}

func TestNeutralityGuardRejectsForbiddenFixtures(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{
			name: "nested-dialect-import",
			src: `package nested
import _ "github.com/xiam/prosa/yaccimport/dialect/postgres"
`,
			wantSub: "must not import dialect package",
		},
		{
			name: "embedded-exported-dialect-field",
			src: `package nested
type Wrapper struct {
	*PG18Helper
}
`,
			wantSub: `exported identifier "PG18Helper"`,
		},
		{
			name: "embedded-qualified-dialect-field",
			src: `package nested
type Wrapper struct {
	ext.MySQLLexTable
}
`,
			wantSub: `exported identifier "MySQLLexTable"`,
		},
		{
			name: "exported-kwlist-func",
			src: `package nested
func ParseKWList() {}
`,
			wantSub: `exported identifier "ParseKWList"`,
		},
		{
			name: "exported-interface-method",
			src: `package nested
type Database interface {
	ParsePostgres()
}
`,
			wantSub: `exported identifier "ParsePostgres"`,
		},
		{
			name: "embedded-exported-interface",
			src: `package nested
type Database interface {
	MySQLDialect
}
`,
			wantSub: `exported identifier "MySQLDialect"`,
		},
		{
			name: "nested-anonymous-struct-field",
			src: `package nested
type Config struct {
	Options struct {
		PostgreSQL int
	}
}
`,
			wantSub: `exported identifier "PostgreSQL"`,
		},
		{
			name: "pegimport-dialect-import",
			src: `package nested
import _ "github.com/xiam/prosa/pegimport/dialect/sample"
`,
			wantSub: "must not import dialect package",
		},
		{
			name: "exported-python-func",
			src: `package nested
func ParsePythonGrammar() {}
`,
			wantSub: `exported identifier "ParsePythonGrammar"`,
		},
		{
			name: "exported-cpython-type",
			src: `package nested
type CPythonLexer struct{}
`,
			wantSub: `exported identifier "CPythonLexer"`,
		},
		{
			name: "exported-pygram-const",
			src: `package nested
const PyGramVersion = 3
`,
			wantSub: `exported identifier "PyGramVersion"`,
		},
		{
			name: "lemonimport-dialect-import",
			src: `package nested
import _ "github.com/xiam/prosa/lemonimport/dialect/sample"
`,
			wantSub: "must not import dialect package",
		},
		{
			name: "exported-sqlite-func",
			src: `package nested
func ParseSQLiteGrammar() {}
`,
			wantSub: `exported identifier "ParseSQLiteGrammar"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := checkGoFileNeutrality("nested/bad.go", tc.src)
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if len(violations) == 0 {
				t.Fatalf("expected neutrality violation for %s, got none", tc.name)
			}
			matched := false
			for _, v := range violations {
				if strings.Contains(v, tc.wantSub) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("violations %v missing expected substring %q", violations, tc.wantSub)
			}
		})
	}
}
