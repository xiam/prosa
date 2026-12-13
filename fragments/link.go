// Package fragments links modern Prosa source files for grammar backends.
package fragments

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type Declaration struct {
	File, Name, Kind, FlatName, Body string
	Line                             int
	ID                               Identity
	Span                             tree.Span
	Expression                       *Expr
	Active                           bool
	TokenOrder                       int
}
type Program struct {
	Language, Version string
	Files             []*Definition
	Selected          *Declaration
	AllDeclarations   []*Declaration
	Tokens            []Identity
	Declarations      []Declaration
	// ValidationDeclarations includes every entry declaration and its transitive
	// dependencies, including inactive rules a backend may need to validate.
	ValidationDeclarations []Declaration
}

// Lookup returns the canonical declaration behind a resolved identity.
func (p *Program) Lookup(id Identity) (*Declaration, bool) {
	for _, d := range p.AllDeclarations {
		if d.ID == id {
			return d, true
		}
	}
	return nil, false
}

func (p *Program) Source() string {
	var b strings.Builder
	if p.Language != "" {
		fmt.Fprintln(&b, "language", p.Language)
	}
	if p.Version != "" {
		fmt.Fprintln(&b, "version", p.Version)
	}
	for _, d := range p.Declarations {
		fmt.Fprintf(&b, "%s %s = %s\n", d.Kind, d.FlatName, d.Body)
	}
	return b.String()
}

type decl struct {
	*Declaration
	deps           []*decl
	syntax         *Syntax
	edits          []edit
	classReference bool
}
type module struct {
	path       string
	names      map[string]*decl
	aliases    map[string]*module
	decls      []*decl
	busy       bool
	definition *Definition
}
type linker struct {
	Program
	files  map[string]*module
	order  []*module
	root   *decl
	limits p.Limits
}

// Link loads an entry file. External operands are typed by their declaration keyword.
func Link(path string, external map[string]string) (*Program, error) {
	return Compile(path, Options{External: external})
}

// CompileFragment selects a public declaration from a rootless fragment.
func CompileFragment(path, selected string, external map[string]string) (*Program, error) {
	if !name(selected) {
		return nil, fmt.Errorf("invalid selected declaration %q", selected)
	}
	return Compile(path, Options{Selected: selected, External: external})
}

// Options selects entry mode, host operands and finite parser work budgets.
// An empty Selected requires a standalone entry unless LexicalOnly is set;
// otherwise Selected names a public declaration in a metadata-free rootless
// fragment. Zero Limits use defaults.
type Options struct {
	Selected    string
	External    map[string]string
	Limits      p.Limits
	LexicalOnly bool
}

// Compile reads and resolves a complete graph with the selected options.
func Compile(path string, options Options) (*Program, error) {
	selected, external := options.Selected, options.External
	if selected != "" && !name(selected) {
		return nil, fmt.Errorf("invalid selected declaration %q", selected)
	}
	l := linker{files: map[string]*module{}, limits: options.Limits}
	entry, e := l.load(path, selected == "" && !options.LexicalOnly)
	if e != nil {
		return nil, e
	}
	if selected != "" {
		l.root = entry.names[selected]
		if l.root == nil {
			return nil, fmt.Errorf("%s: unknown selected declaration %s", entry.path, selected)
		}
	} else if options.LexicalOnly {
		if len(entry.decls) == 0 {
			return nil, fmt.Errorf("%s: lexical-only fragment has no declarations", entry.path)
		}
	} else if l.root == nil || l.Language == "" {
		return nil, fmt.Errorf("%s: entry requires language and root", entry.path)
	}
	used := map[string]bool{}
	reserved := map[string]bool{}
	for n := range external {
		used[n] = true
	}
	for _, m := range l.order {
		for n := range m.names {
			reserved[n] = true
		}
	}
	for _, m := range l.order {
		for _, d := range m.decls {
			n := d.Name
			for i := 2; used[n]; i++ {
				n = fmt.Sprintf("%s_%d", d.Name, i)
				for reserved[n] {
					i++
					n = fmt.Sprintf("%s_%d", d.Name, i)
				}
			}
			used[n] = true
			d.FlatName = n
		}
	}
	for _, m := range l.order {
		l.Files = append(l.Files, m.definition)
		for _, d := range m.decls {
			l.AllDeclarations = append(l.AllDeclarations, d.Declaration)
			expr, err := convert(d.syntax.Children[0], m, d, external)
			if err != nil {
				return nil, err
			}
			d.Expression = expr
			sp := d.syntax.Children[0].Span()
			d.Body = lower(m.definition.Source, sp.Start, sp.End, d.edits)
		}
	}
	if l.root != nil {
		l.Selected = l.root.Declaration
	}

	visited := map[*decl]bool{}
	var visit func(*decl)
	visit = func(d *decl) {
		if visited[d] {
			return
		}
		visited[d] = true
		for _, dep := range d.deps {
			visit(dep)
		}
	}
	if l.root != nil {
		visit(l.root)
		for _, d := range entry.decls {
			if d.Kind == "token" || d.Kind == "skip" {
				visit(d)
			}
		}
	} else {
		for _, d := range entry.decls {
			visit(d)
		}
	}
	reachable := maps.Clone(visited)
	for _, d := range entry.decls {
		visit(d)
	}
	for _, m := range l.order {
		for _, d := range m.decls {
			d.Active = reachable[d]
			if d.Active && d.Kind == "token" {
				d.TokenOrder = len(l.Tokens)
				l.Tokens = append(l.Tokens, d.ID)
			}
			if visited[d] {
				l.ValidationDeclarations = append(l.ValidationDeclarations, *d.Declaration)
			}
			if reachable[d] {
				l.Declarations = append(l.Declarations, *d.Declaration)
			}
		}
	}
	return &l.Program, nil
}

func name(s string) bool {
	if s == "" || strings.Contains(" language version import as class pattern token skip node expr root ", " "+s+" ") {
		return false
	}
	for i, r := range s {
		if i == 0 && !identifierStart(r) || !identifierPart(r) {
			return false
		}
	}
	return true
}

func resolve(dir, path string) (string, error) {
	if path == "" || filepath.IsAbs(path) || strings.Contains(path, ":") {
		return "", fmt.Errorf("expected relative import path, got %q", path)
	}
	// Keep parent components until the filesystem has followed preceding symlinks.
	base := dir + string(filepath.Separator) + path
	if strings.HasSuffix(path, ".prosa") {
		return base, nil
	}
	a, b := base+".prosa", base+string(filepath.Separator)+"root.prosa"
	var found []string
	for _, p := range []string{a, b} {
		info, e := os.Stat(p)
		if e == nil && info.Mode().IsRegular() {
			found = append(found, p)
		} else if e != nil && !os.IsNotExist(e) && !errors.Is(e, syscall.ENOTDIR) &&
			!errors.Is(e, syscall.ELOOP) && !errors.Is(e, syscall.ENAMETOOLONG) {
			return "", e
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("import %q: expected exactly one of %s and %s (found %d)", path, a, b, len(found))
	}
	return found[0], nil
}
func (l *linker) load(path string, entry bool) (*module, error) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		path = cwd + string(filepath.Separator) + path
	}
	path, e := filepath.EvalSymlinks(path)
	if e != nil {
		return nil, e
	}
	if m := l.files[path]; m != nil {
		if m.busy {
			return nil, fmt.Errorf("import cycle through %s", path)
		}
		return m, nil
	}
	info, e := os.Stat(path)
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected a regular Prosa source file", path)
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	definition, e := ReadWithLimits(path, string(data), l.limits)
	if e != nil {
		return nil, e
	}
	m := &module{path: path, names: map[string]*decl{}, aliases: map[string]*module{}, busy: true, definition: definition}
	l.files[path] = m
	l.order = append(l.order, m)
	lineStarts := []int{0}
	for i := 0; i < len(data); i++ {
		if data[i] == '\r' {
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
			}
			lineStarts = append(lineStarts, i+1)
		} else if data[i] == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}
	for _, n := range definition.AST.Children {
		ts := n.tokens()
		kind := string(n.Info().Kind)
		fail := func(msg string) (*module, error) {
			return nil, syntaxError(path, string(data), n.Span().Start, "%s", msg)
		}
		switch kind {
		case "language", "version":
			if !entry {
				return fail("metadata requires an entry and one value")
			}
			if kind == "language" {
				if l.Language != "" {
					return fail("invalid or duplicate language")
				}
				l.Language = ts[1].Text
			} else {
				if l.Version != "" {
					return fail("invalid or duplicate version")
				}
				l.Version = ts[1].Text
			}
		case "import":
			rel := decoded(ts[1])
			alias := strings.TrimSuffix(filepath.Base(rel), ".prosa")
			if len(ts) > 2 {
				alias = ts[3].Text
			}
			if !name(alias) || m.aliases[alias] != nil || m.names[alias] != nil {
				return fail("invalid or duplicate namespace " + alias)
			}
			target, e := resolve(filepath.Dir(path), rel)
			if e != nil {
				var pathError *os.PathError
				if errors.As(e, &pathError) {
					return nil, fmt.Errorf("%s: %w", syntaxError(path, string(data), n.Span().Start, "import %q", rel), e)
				}
				return fail(e.Error())
			}
			dep, e := l.load(target, false)
			if e != nil {
				return nil, fmt.Errorf("%s: %w", syntaxError(path, string(data), n.Span().Start, "import %q", rel), e)
			}
			m.aliases[alias] = dep
			definition.Imports = append(definition.Imports, &Import{info: tree.NewEnvelope("import", n.Span()), Alias: alias, Path: rel, Target: dep.definition})
		default:
			name := ts[1].Text
			if m.names[name] != nil || m.aliases[name] != nil {
				return fail("invalid or duplicate declaration " + name)
			}
			line := sort.Search(len(lineStarts), func(i int) bool { return lineStarts[i] > n.Span().Start })
			d := &decl{Declaration: &Declaration{File: path, Name: name, Kind: kind, Line: line, ID: Identity{path, name}, Span: n.Span(), TokenOrder: -1}, syntax: n.Children[0]}
			if kind == "root" {
				if !entry || l.root != nil {
					return fail("only the entry may declare one root")
				}
				l.root = d
			}
			m.names[name] = d
			m.decls = append(m.decls, d)
		}
	}
	m.busy = false
	return m, nil
}
