package fragments

import (
	"errors"
	"fmt"
	p "github.com/xiam/leafkit/parser"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xiam/leafkit/tree"
)

func TestDiamondIdentityAndFragmentSelection(t *testing.T) {
	dir := t.TempDir()
	countSource := "// defining fragment\r\nnode Count = Number->value\r\n"
	count := put(t, dir, "count.prosa", countSource)
	put(t, dir, "left.prosa", "import \"count\"\nnode Left = count.Count")
	put(t, dir, "right.prosa", "import \"./count.prosa\" as c\nnode Right = c.Count")
	entry := put(t, dir, "main.prosa", "language Test\nimport \"left\"\nimport \"right\"\nroot Main = left.Left | right.Right")
	p, err := Link(entry, map[string]string{"Number": "token"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 4 {
		t.Fatalf("canonical files: %d", len(p.Files))
	}
	left, right := p.Files[0].Imports[0].Target, p.Files[0].Imports[1].Target
	shared := left.Imports[0].Target
	if shared != right.Imports[0].Target || shared.Path != count {
		t.Fatal("diamond did not share its canonical definition root")
	}
	if shared.Info().Span != (tree.Span{Source: tree.SourceID(count), End: len(countSource)}) {
		t.Fatal(shared.Info())
	}
	if err := tree.Validate(p.Files[0]); err != nil {
		t.Fatalf("composed shared AST: %v", err)
	}
	selected, err := CompileFragment(count, "Count", map[string]string{"Number": "token"})
	if err != nil {
		t.Fatal(err)
	}
	linked, ok := p.Lookup(Identity{count, "Count"})
	if !ok {
		t.Fatal("missing linked Count")
	}
	if linked.ID != selected.Selected.ID || !reflect.DeepEqual(linked.Expression, selected.Selected.Expression) {
		t.Fatal("imported and selected Count differ")
	}
	capture := findExpr(linked.Expression, Capture)
	reference := findExpr(linked.Expression, ReferenceExpr)
	if capture == nil || capture.Text != "value" || reference == nil || reference.Reference.Kind != "token" || !reference.Reference.External {
		t.Fatal(linked.Expression)
	}
	sp := reference.Span
	if string(sp.Source) != count || countSource[sp.Start:sp.End] != "Number" || linked.Line != 2 {
		t.Fatal(sp, linked.Line)
	}
	flat := put(t, dir, "flat.prosa", p.Source())
	again, err := Link(flat, map[string]string{"Number": "token"})
	if err != nil || again.Source() != p.Source() {
		t.Fatal("source round trip", err)
	}
	if _, err := CompileFragment(count, "Missing", nil); err == nil {
		t.Fatal("selected missing declaration")
	}
	if _, err := Link(count, nil); err == nil {
		t.Fatal("rootless fragment accepted as standalone")
	}
}
func findExpr(e *Expr, kind ExprKind) *Expr {
	if e.Kind == kind {
		return e
	}
	for _, c := range e.Children {
		if found := findExpr(c, kind); found != nil {
			return found
		}
	}
	return nil
}
func TestTypedExpressionsAndActivation(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "lib.prosa", `class Digits = 0-9
class Folded = i[a-z] | ^(@Digits | "é")
pattern Word = i"Ab" [@Folded]+
token Unused = "unused"
node Dead = "dead"
`)
	input := `language Example
import "lib"
token First = lib.Word{2}
token Second = "2"
node Inactive = Second?
root File = { (First->items)* ("a" | Second)->tail
 (Second+)? }
`
	p, err := Link(put(t, dir, "main.prosa", input), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tokens) != 2 || p.Tokens[0].Name != "First" || p.Tokens[1].Name != "Second" {
		t.Fatal(p.Tokens)
	}
	for _, d := range p.Declarations {
		if !d.Active {
			t.Fatal("inactive delivered", d.Name)
		}
	}
	inactive, _ := p.Lookup(Identity{filepath.Join(dir, "main.prosa"), "Inactive"})
	if inactive.Active || findExpr(inactive.Expression, Optional) == nil {
		t.Fatal(inactive)
	}
	first, _ := p.Lookup(p.Tokens[0])
	if first.TokenOrder != 0 || findExpr(first.Expression, Exact).Count != "2" {
		t.Fatal(first)
	}
	folded, _ := p.Lookup(Identity{filepath.Join(dir, "lib.prosa"), "Folded"})
	if findExpr(folded.Expression, Fold) == nil || findExpr(folded.Expression, Complement) == nil {
		t.Fatal(folded.Expression)
	}
	unused, _ := p.Lookup(Identity{filepath.Join(dir, "lib.prosa"), "Unused"})
	if unused.Active || unused.TokenOrder != -1 {
		t.Fatal(unused)
	}
	// Flattening preserves source spelling while references use their flat names.
	if !strings.Contains(p.Source(), `token First = Word{2}`) {
		t.Fatal(p.Source())
	}
}
func TestReaderLocationsAndInvalidInput(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`node N = Missing`, "Missing"},
		{`class C = i"ab"`, "one scalar"},
		{`token T = [i"ab"]`, "one scalar"},
		{`class C = "ab"`, "one scalar"},
		{`node N = ""`, "empty node literal"},
		{`node N = "x"->root`, "expected"},
		{`node N = "x"*->value`, "expected"},
		{"pattern P = \"x\"{\n2}", "expected"},
		{"node N = \"x\\z\"", "string"},
		{"node N = \"x\n\"", "string"},
		{`node N = ("x" |)`, "expected"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			dir := t.TempDir()
			lib := put(t, dir, "lib.prosa", "// first\r\n"+tc.body)
			entry := put(t, dir, "main.prosa", "language Test\nimport \"lib\"\nroot File = \"ok\"")
			_, err := Link(entry, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), lib+":2") {
				t.Fatalf("wanted defining file/line and %q, got %v", tc.want, err)
			}
		})
	}
	_, err := Read("memory.prosa", "language Test\nnode N = $\n")
	var diagnostic *Diagnostic
	if !errors.As(err, &diagnostic) || diagnostic.Line != 2 || diagnostic.Span.Start != strings.Index("language Test\nnode N = $\n", "$") {
		t.Fatal(err)
	}
	for _, input := range []string{"language X\nroot F = \"x\" root G = \"y\"", "language X\nroot F = { \"x\" } suffix", "version 1 . 2 . 3", string([]byte{0xff})} {
		if _, err := Read("memory.prosa", input); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
func TestReaderLayoutAndEscapes(t *testing.T) {
	input := "// start\rlanguage Test\r\nversion 01.2.3\nclass Slash = \"/\"\npattern P = { i\"é\" // } not a brace\r\n [\"\\t\" | \"\\n\" | \"\\r\" | \"\\\\\" | \"\\\"\"]{2}\n}\nnode N = \"//\" // final"
	def, err := Read("memory.prosa", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(def.AST.Children) != 5 {
		t.Fatal(len(def.AST.Children))
	}
	if err := tree.Validate(def); err != nil {
		t.Fatal(err)
	}
	for _, n := range def.AST.Children {
		if n.Span().Source != "memory.prosa" || n.Span().Start >= n.Span().End {
			t.Fatal(n.Info())
		}
	}
	if _, err := Read("empty.prosa", "// empty\n"); err != nil {
		t.Fatal(err)
	}
}

func TestImportedStructuredDiagnostic(t *testing.T) {
	for _, body := range []string{"node Count = $", `node Count = ("x" |)`} {
		dir := t.TempDir()
		lib := put(t, dir, "count.prosa", "// defining source\r\n"+body)
		middle := put(t, dir, "middle.prosa", "import \"count\"\n")
		entry := put(t, dir, "main.prosa", "language Test\nimport \"middle\"\nroot File = \"x\"\n")
		_, err := Link(entry, nil)
		var diagnostic *Diagnostic
		if !errors.As(err, &diagnostic) || diagnostic.Span.Source != tree.SourceID(lib) || diagnostic.Line != 2 {
			t.Fatalf("lost defining diagnostic: %v", err)
		}
		for _, path := range []string{entry, middle, lib} {
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("missing import context %s: %v", path, err)
			}
		}
	}
}

func TestLargeGrammarAndExactCounts(t *testing.T) {
	dir := t.TempDir()
	var source strings.Builder
	source.WriteString("language X\nroot R = \"x\"\n")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&source, "node R%d = \"x\"\n", i)
	}
	program, err := Link(put(t, dir, "large.prosa", source.String()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(program.ValidationDeclarations) != 5001 || len(program.AllDeclarations) != 5001 || program.Source() != "language X\nroot R = \"x\"\n" {
		t.Fatal("lost large-grammar declarations")
	}
	count := "000100000000000000000000000000000000000000000"
	path := put(t, dir, "count.prosa", "language X\nroot R = \"x\"{"+count+"}\n")
	program, err = Link(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if exact := findExpr(program.Selected.Expression, Exact); exact == nil || exact.Count != count {
		t.Fatal("lost exact decimal count")
	}
	again, err := Link(put(t, dir, "flat.prosa", program.Source()), nil)
	if err != nil || again.Source() != program.Source() || findExpr(again.Selected.Expression, Exact).Count != count {
		t.Fatal("large-count round trip", err)
	}
}
func TestParserLimitIdentityThroughImports(t *testing.T) {
	dir := t.TempDir()
	// The small file needs less work than its imported definition. Find a finite
	// step budget that admits the entry and rejects the imported file.
	var definitions strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&definitions, "node N%d = \"x\"\n", i)
	}
	large := definitions.String()
	largePath := put(t, dir, "large.prosa", large)
	entrySource := "language X\nimport \"large\"\nroot R = \"x\"\n"
	entry := put(t, dir, "main.prosa", entrySource)
	limits := p.Limits{Steps: 1000}
	if _, err := ReadWithLimits(entry, entrySource, limits); err != nil {
		t.Fatalf("entry exceeds fixture budget: %v", err)
	}
	if _, err := ReadWithLimits(largePath, large, limits); !errors.Is(err, p.ErrLimit) {
		t.Fatalf("direct limit identity: %v", err)
	}
	_, err := Compile(entry, Options{Limits: limits})
	if !errors.Is(err, p.ErrLimit) || !strings.Contains(err.Error(), entry) {
		t.Fatalf("imported limit identity/context: %v", err)
	}
}
func TestSyntaxDiagnosticExactPositions(t *testing.T) {
	for _, tc := range []struct {
		source string
		at     int
		line   int
	}{
		{"language X\n  root R = {\n    (\"x\" |\n    )\n}\n", strings.Index("language X\n  root R = {\n    (\"x\" |\n    )\n}\n", ")"), 4},
		{"language X\nroot R = lib.", len("language X\nroot R = lib."), 2},
		{"language X\nroot R = \"x\"?*", len("language X\nroot R = \"x\"?"), 2},
	} {
		_, err := Read("memory.prosa", tc.source)
		var diagnostic *Diagnostic
		if !errors.As(err, &diagnostic) || diagnostic.Span.Start != tc.at || diagnostic.Line != tc.line {
			t.Fatalf("wanted line %d byte %d, got %v", tc.line, tc.at, err)
		}
	}
}

func TestImportFilesystemErrorIdentity(t *testing.T) {
	dir := t.TempDir()
	hidden := put(t, dir, "private/hidden.prosa", `token Number = "x"`)
	private := filepath.Dir(hidden)
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(private, 0700)
	if _, err := os.Stat(hidden); !errors.Is(err, fs.ErrPermission) {
		t.Skip("filesystem permissions are bypassed by this user")
	}
	for _, spelling := range []string{"private/hidden", "private/hidden.prosa"} {
		t.Run(spelling, func(t *testing.T) {
			entry := put(t, dir, "main.prosa", "language X\nimport \""+spelling+"\"\nroot R = \"x\"\n")
			_, err := Link(entry, nil)
			var pathError *fs.PathError
			if !errors.Is(err, fs.ErrPermission) || !errors.As(err, &pathError) || !strings.Contains(err.Error(), entry+":2") {
				t.Fatalf("filesystem error identity/context: %v", err)
			}
		})
	}
}
func TestImportResolutionSourceDiagnostics(t *testing.T) {
	for _, spelling := range []string{"/absolute.prosa", "missing", "both"} {
		dir := t.TempDir()
		put(t, dir, "both.prosa", "")
		put(t, dir, "both/root.prosa", "")
		entry := put(t, dir, "main.prosa", "language X\nimport \""+spelling+"\"\nroot R = \"x\"\n")
		_, err := Link(entry, nil)
		var diagnostic *Diagnostic
		if !errors.As(err, &diagnostic) || diagnostic.Span.Source != tree.SourceID(entry) || diagnostic.Line != 2 {
			t.Fatalf("source error lost import diagnostic: %v", err)
		}
	}
}

func TestSkipDeclarationsAndReferences(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "lex.prosa", `class Space = " " | "\t" | "\n"
pattern Comment = "//" [^("\r" | "\n")]*
skip ImportedSkip = [@Space]+
`)
	entry := put(t, dir, "main.prosa", `language Skips
import "lex"
skip WS = [@lex.Space]+
skip LineComment = lex.Comment
token Ident = [a-z]+
root File = Ident+
`)
	prog, err := Link(entry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(prog.Tokens) != 1 || prog.Tokens[0].Name != "Ident" {
		t.Fatalf("unexpected Tokens: %v", prog.Tokens)
	}
	// Entry skip declarations and their lexical dependencies are active; imported skip is inactive.
	ws, ok := prog.Lookup(Identity{entry, "WS"})
	if !ok || !ws.Active || ws.Kind != "skip" || ws.TokenOrder != -1 {
		t.Fatalf("unexpected WS decl: %#v", ws)
	}
	commentPat, ok := prog.Lookup(Identity{filepath.Join(dir, "lex.prosa"), "Comment"})
	if !ok || !commentPat.Active {
		t.Fatalf("expected Comment dependency of skip LineComment to be active: %#v", commentPat)
	}
	importedSkip, ok := prog.Lookup(Identity{filepath.Join(dir, "lex.prosa"), "ImportedSkip"})
	if !ok || importedSkip.Active {
		t.Fatalf("expected imported skip to remain inactive: %#v", importedSkip)
	}
	// Round-trip linked Source() preserves skip declarations cleanly.
	flat := put(t, dir, "flat.prosa", prog.Source())
	again, err := Link(flat, nil)
	if err != nil || again.Source() != prog.Source() {
		t.Fatalf("skip Source round-trip failed: %v\n%s", err, prog.Source())
	}

	// Referencing skip from any declaration or using skip as an identifier is rejected.
	for _, tc := range []struct {
		name, src, want string
	}{
		{"node-ref-skip", "language X\nskip WS = \" \"+\nroot R = WS\n", "expected token node anyof expr root reference"},
		{"token-ref-skip", "language X\nskip WS = \" \"+\ntoken T = WS\nroot R = T\n", "expected class pattern reference"},
		{"skip-ref-skip", "language X\nskip WS = \" \"+\nskip WS2 = WS\nroot R = \"a\"\n", "expected class pattern reference"},
		{"skip-ref-token", "language X\ntoken T = \"a\"\nskip WS = T\nroot R = T\n", "expected class pattern reference"},
		{"class-ref-skip", "language X\nskip WS = \" \"+\nclass C = @WS\nroot R = \"a\"\n", "expected class reference"},
		{"reserved-decl-name", "language X\ntoken skip = \"x\"\nroot R = \"x\"\n", "expected declaration"},
		{"reserved-capture-name", "language X\ntoken T = \"x\"\nroot R = T->skip\n", "expected declaration"},
		{"reserved-import-alias", "language X\nimport \"lex\" as skip\nroot R = \"x\"\n", "expected declaration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := put(t, dir, tc.name+".prosa", tc.src)
			if _, err := Link(p, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q, got %v", tc.want, err)
			}
		})
	}
}

func TestExprDeclarationsAndReferences(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "lex.prosa", `token Plus = "+"
token Ident = [a-z]+
node TypeName = Ident
`)
	entry := put(t, dir, "main.prosa", `language Calc
import "lex"
node left = lex.Ident
node tail = lex.Ident
expr Value = {
    atom lex.Ident | "(" Value ")";
    prefix 30 "-" as Neg;
    infix left 10 lex.Plus as Add;
    infix right 20 "^" as Pow;
    infix nonassoc 5 "=" as Eq;
    postfix 40 "::" as Cast tail lex.TypeName->target;
    postfix 40 "++";
}
root File = Value | left | tail
`)
	prog, err := Link(entry, nil)
	if err != nil {
		t.Fatal(err)
	}
	val, ok := prog.Lookup(Identity{entry, "Value"})
	if !ok || val.Kind != "expr" || !val.Active || val.Expression.Kind != ExprBody {
		t.Fatalf("unexpected Value decl: %#v", val)
	}
	if len(val.Expression.Children) != 7 {
		t.Fatalf("expected atom + 6 ops, got %d", len(val.Expression.Children))
	}
	flat := put(t, dir, "flat.prosa", prog.Source())
	again, err := Link(flat, nil)
	if err != nil || again.Source() != prog.Source() {
		t.Fatalf("expr Source round-trip failed: %v\n%s", err, prog.Source())
	}

	for _, tc := range []struct {
		name, src, want string
	}{
		{"op-match-node", "language X\ntoken A = \"a\"\nnode N = A\nexpr E = { atom A; prefix 10 N }\nroot R = E\n", "expected token reference"},
		{"op-match-empty-lit", "language X\ntoken A = \"a\"\nexpr E = { atom A; prefix 10 \"\" }\nroot R = E\n", "empty node literal"},
		{"reserved-expr-decl", "language X\nnode expr = \"a\"\nroot R = \"a\"\n", "expected declaration"},
		{"reserved-expr-capture", "language X\ntoken A = \"a\"\nroot R = A->expr\n", "expected declaration"},
		{"reserved-expr-alias", "language X\nimport \"lex\" as expr\nroot R = \"a\"\n", "expected declaration"},
		{"reserved-anyof-decl", "language X\nnode anyof = \"a\"\nroot R = \"a\"\n", "expected declaration"},
		{"reserved-anyof-capture", "language X\ntoken A = \"a\"\nroot R = A->anyof\n", "expected declaration"},
		{"reserved-anyof-alias", "language X\nimport \"lex\" as anyof\nroot R = \"a\"\n", "expected declaration"},
		{"expr-ref-anyof", "language X\nanyof A = \"a\" | \"b\"\nexpr E = atom A\nroot R = E\n", "expected token node expr root reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := put(t, dir, tc.name+".prosa", tc.src)
			if _, err := Link(p, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q, got %v", tc.want, err)
			}
		})
	}
}
