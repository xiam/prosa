package gogen

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
)

// Options controls the caller-owned package, optional host rule selection,
// default LeafKit choice policy ("first" when empty, or "longest"), and
// pure ByteScan lexical-only emission.
// A nil Bindings emits a standalone parser unless LexicalOnly is set;
// nonnil Bindings emits host rule functions.
type Options struct {
	Package      string
	Bindings     *Bindings
	EntryRule    string
	ChoicePolicy string
	LexicalOnly  bool
}
type measureKey struct {
	expr          *f.Expr
	mode, operand string
}
type generator struct {
	declarationIndex   map[f.Identity]*f.Declaration
	constantProofs     map[string]map[f.Identity]interval
	recursive          map[f.Identity]bool
	hasRecursion       bool
	measurements       map[measureKey]interval
	p                  *f.Program
	ir                 *codegenir.Module
	options            Options
	rules              map[f.Identity]RuleBinding
	autoBound          map[f.Identity]bool
	names              map[f.Identity]string
	declarations       []*f.Declaration
	literals           []string
	literalSet         map[string]bool
	imports            map[string]string
	usedCore           bool
	usedMath           bool
	usedUnicode        bool
	usedProsaEmptyLex  bool
	usedProsaFold      bool
	usedProsaASCIIFold bool
	currentDecl        f.Identity
	declUsedMath       map[f.Identity]bool
}
type emitted struct{ Name, Parameters, Result, Body string }
type tokenModel struct {
	Internal, Public, Rule string
	Skip, Named            bool
}
type fileModel struct {
	Package            string
	Imports            []emitted
	Functions          []emitted
	Tokens             []tokenModel
	HasSkips           bool
	HasAnyof           bool
	Start              string
	StartRule          string
	Recovery           []recoveryProduction
	Standalone         bool
	LexicalOnly        bool
	NeedEmptyLex       bool
	NeedFold           bool
	NeedASCIIFold      bool
	Runtime            string
	RegisterName       string
	RegisterParameters string
	RecursiveRules     []emitted
}

//go:embed file.go.tmpl
var fileTemplate string

//go:embed runtime.go.txt
var runtimeTemplate string

// Generate validates every entry declaration and its imported dependencies
// before executing the template over resolved declarations. It never reparses
// Program.Source or Declaration.Body.
func Generate(p *f.Program, options Options) ([]byte, error) {
	return generate(p, options, nil)
}

func generate(p *f.Program, options Options, checked func(*generator)) ([]byte, error) {
	if p == nil || (!options.LexicalOnly && p.Selected == nil) {
		return nil, fmt.Errorf("missing resolved selection")
	}
	if options.LexicalOnly {
		if options.Bindings != nil {
			return nil, fmt.Errorf("lexical-only and bindings are mutually exclusive")
		}
		if options.EntryRule != "" {
			return nil, fmt.Errorf("lexical-only and entry-rule are mutually exclusive")
		}
		if options.ChoicePolicy != "" {
			return nil, fmt.Errorf("choice-policy does not apply to lexical-only mode")
		}
		if p.Language != "" {
			return nil, fmt.Errorf("lexical-only requires a metadata-free rootless lexical fragment")
		}
		if len(p.Files) == 0 || len(p.ValidationDeclarations) == 0 {
			return nil, fmt.Errorf("lexical-only fragment has no declarations")
		}
	}
	if !token.IsIdentifier(options.Package) || token.Lookup(options.Package).IsKeyword() || options.Package == "_" {
		return nil, fmt.Errorf("invalid Go package %q", options.Package)
	}
	if _, err := choicePolicyExpr(options.ChoicePolicy); err != nil {
		return nil, err
	}
	g := &generator{p: p, options: options, rules: map[f.Identity]RuleBinding{}, autoBound: map[f.Identity]bool{}, names: map[f.Identity]string{}, literalSet: map[string]bool{}, imports: map[string]string{}, declUsedMath: map[f.Identity]bool{}}
	selected, err := codegenir.ResolveEntry(p, options.EntryRule)
	if err != nil {
		var entryErr *codegenir.EntryRuleError
		if errors.As(err, &entryErr) {
			return nil, &EntryRuleError{Err: entryErr.Err}
		}
		return nil, err
	}
	prefix := "Prosa"
	if options.Bindings != nil && options.Bindings.Prefix != "" {
		prefix = options.Bindings.Prefix
	}
	for _, d := range p.AllDeclarations {
		n := prefix + d.FlatName
		if !token.IsIdentifier(n) || token.Lookup(n).IsKeyword() {
			err := g.fail(d, d.Expression, "invalid generated name %q", n)
			if options.Bindings != nil {
				return nil, &BindingError{Err: err}
			}
			return nil, err
		}
		g.names[d.ID] = n
	}
	lists, err := g.lowerRecursiveLists()
	if err != nil {
		return nil, err
	}
	p = g.p
	if selected != nil && len(lists) > 0 {
		selected, _ = g.lookup(selected.ID)
	}
	if err := g.bind(); err != nil {
		return nil, err
	}
	if err := g.validate(); err != nil {
		return nil, err
	}
	if err := g.validateListBoundaries(selected, lists); err != nil {
		return nil, err
	}
	mode := codegenir.ModeStandalone
	if options.LexicalOnly {
		mode = codegenir.ModeLexicalOnly
	} else if options.Bindings != nil {
		mode = codegenir.ModeHost
	}
	rulePolicies := make(map[f.Identity]codegenir.RulePolicy, len(g.rules))
	for id, rb := range g.rules {
		rulePolicies[id] = codegenir.RulePolicy{
			ChoicePolicy:       codegenir.ChoicePolicy(rb.ChoicePolicy),
			Lookahead:          rb.Lookahead,
			UnboundedLookahead: rb.UnboundedLookahead,
		}
	}
	irMod, err := codegenir.Lower(g.p, codegenir.Options{
		Mode:         mode,
		EntryRule:    options.EntryRule,
		ChoicePolicy: codegenir.ChoicePolicy(options.ChoicePolicy),
		RulePolicies: rulePolicies,
	})
	if err != nil {
		var entryErr *codegenir.EntryRuleError
		if errors.As(err, &entryErr) {
			return nil, &EntryRuleError{Err: entryErr.Err}
		}
		return nil, err
	}
	g.ir = irMod
	g.literals = irMod.Literals
	for _, sym := range irMod.Symbols {
		d, _ := g.lookup(sym.ID)
		g.declarations = append(g.declarations, d)
	}
	if options.Bindings != nil && irMod.HasRecursion {
		g.hasRecursion = true
	}
	m := fileModel{
		Package:     options.Package,
		Standalone:  options.Bindings == nil && !options.LexicalOnly,
		LexicalOnly: options.LexicalOnly,
		HasAnyof:    irMod.HasAnyof,
	}
	for _, d := range g.declarations {
		g.currentDecl = d.ID
		b := g.rules[d.ID]
		e := emitted{Name: g.names[d.ID]}
		if rule, ok := irMod.RuleByID(d.ID); ok {
			e.Result = "p.Rule"
			switch rule.Symbol.Kind {
			case codegenir.SymbolExpr:
				e.Body = g.emitExprRule(d, rule, b)
				if options.Bindings != nil {
					if b.Guard != "" {
						e.Body = fmt.Sprintf("p.Guard(%s, %s)", e.Body, b.Guard)
					}
					for i, p := range b.Parameters {
						if i > 0 {
							e.Parameters += ", "
						}
						e.Parameters += p.Name + " " + p.Type
					}
				}
			case codegenir.SymbolAnyof:
				slot, kind := strconv.Quote(d.FlatName), fmt.Sprintf("tree.Kind(%q)", d.FlatName)
				if options.Bindings != nil {
					// bind refuses anyof bindings without slot and kind.
					slot, kind = b.Slot, b.Kind
				}
				alts := rule.Anyof.Alternatives
				parts := make([]string, len(alts))
				for i, alt := range alts {
					parts[i] = fmt.Sprintf("p.Make(%s, %s, %s)", slot, kind, g.emitExpr(alt, b))
					if options.Bindings != nil && b.Guard != "" {
						parts[i] = fmt.Sprintf("p.Guard(%s, %s)", parts[i], b.Guard)
					}
				}
				e.Body = fmt.Sprintf("p.Choose(p.ChoiceSpec{Policy: p.All, Slot: %s}, %s)", slot, strings.Join(parts, ", "))
				if options.Bindings != nil {
					for i, p := range b.Parameters {
						if i > 0 {
							e.Parameters += ", "
						}
						e.Parameters += p.Name + " " + p.Type
					}
				}
			case codegenir.SymbolNode, codegenir.SymbolRoot:
				e.Body = g.emitExpr(rule.Body, b)
				if options.Bindings == nil {
					e.Body = fmt.Sprintf("p.Make(%q, tree.Kind(%q), %s)", d.FlatName, d.FlatName, e.Body)
				} else {
					if b.Slot != "" {
						e.Body = fmt.Sprintf("p.Make(%s, %s, %s)", b.Slot, b.Kind, e.Body)
					}
					if b.Guard != "" {
						e.Body = fmt.Sprintf("p.Guard(%s, %s)", e.Body, b.Guard)
					}
					for i, p := range b.Parameters {
						if i > 0 {
							e.Parameters += ", "
						}
						e.Parameters += p.Name + " " + p.Type
					}
				}
			}
		} else if options.Bindings == nil {
			if d.Kind == "class" {
				e.Result = "core.Class"
				e.Body = g.class(d.Expression)
			} else {
				e.Result = "scan.Rule"
				e.Body = g.lex(d.Expression)
			}
		} else {
			return nil, g.fail(d, d.Expression, "host mode does not emit lexical declarations; bind tokens in the host")
		}
		m.Functions = append(m.Functions, e)
	}
	if options.LexicalOnly {
		needScan := false
		needCore := g.usedCore
		for _, fn := range m.Functions {
			if fn.Result == "scan.Rule" {
				needScan = true
			}
			if fn.Result == "core.Class" {
				needCore = true
			}
		}
		if g.usedProsaEmptyLex {
			m.NeedEmptyLex = true
			needScan = true
			needCore = true
		}
		if g.usedProsaFold {
			m.NeedFold = true
			needCore = true
		}
		if g.usedProsaASCIIFold {
			m.NeedASCIIFold = true
			needCore = true
		}
		if needScan {
			g.imports["scan"] = "github.com/xiam/bytescan"
		}
		if needCore {
			g.imports["core"] = "github.com/xiam/bytescan/rules/core"
		}
		if m.NeedFold || g.usedUnicode {
			g.imports["unicode"] = "unicode"
		}
	} else if options.Bindings == nil {
		tokenIdx, skipIdx := 0, 0
		for _, d := range g.declarations {
			if d.Kind == "token" {
				m.Tokens = append(m.Tokens, tokenModel{Internal: fmt.Sprintf("$token%d", tokenIdx), Public: d.FlatName, Rule: g.names[d.ID] + "()", Named: true})
				tokenIdx++
			} else if d.Kind == "skip" {
				m.Tokens = append(m.Tokens, tokenModel{Internal: fmt.Sprintf("$skip%d", skipIdx), Rule: g.names[d.ID] + "()", Skip: true})
				skipIdx++
				m.HasSkips = true
			}
		}
		for i, lit := range g.literals {
			m.Tokens = append(m.Tokens, tokenModel{Internal: fmt.Sprintf("$literal%d", i), Public: fmt.Sprintf("$literal%d", i), Rule: "core.Literal(" + strconv.Quote(lit) + ")"})
		}
		if g.usedProsaFold {
			m.NeedFold = true
		}
		if g.usedProsaASCIIFold {
			m.NeedASCIIFold = true
		}
		if selected.Kind == "expr" {
			m.Start = fmt.Sprintf("p.Make(%q, tree.Kind(%q), %s())", selected.FlatName, selected.FlatName, g.names[selected.ID])
		} else if isParserRuleKind(selected.Kind) {
			m.Start = g.names[selected.ID] + "()"
		}
		if m.Start != "" {
			m.StartRule = g.names[selected.ID]
			m.Recovery = g.recoveryProductions()
		}
		g.imports["errors"] = "errors"
		rt, err := template.New("runtime").Parse(runtimeTemplate)
		if err != nil {
			return nil, err
		}
		var rtOut bytes.Buffer
		if err := rt.Execute(&rtOut, m); err != nil {
			return nil, err
		}
		m.Runtime = rtOut.String()
		for alias, path := range map[string]string{"fmt": "fmt", "io": "io", "sort": "sort", "strings": "strings", "utf8": "unicode/utf8", "scan": "github.com/xiam/bytescan", "core": "github.com/xiam/bytescan/rules/core", "p": "github.com/xiam/leafkit/parser", "tree": "github.com/xiam/leafkit/tree"} {
			g.imports[alias] = path
		}
		g.imports["cursor"] = "github.com/xiam/bytescan/cursor"
		if m.NeedFold || g.usedUnicode {
			g.imports["unicode"] = "unicode"
		}
	} else {
		g.imports["p"] = "github.com/xiam/leafkit/parser"
		used := map[string]bool{"p": true}
		for _, fn := range m.Functions {
			src := "package x; func " + fn.Name + "(" + fn.Parameters + ") " + fn.Result + " { return " + fn.Body + " }"
			file, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
			if err != nil {
				return nil, &BindingError{Err: err}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := s.X.(*ast.Ident); ok {
						used[id.Name] = true
					}
				}
				return true
			})
		}
		for a, path := range options.Bindings.Imports {
			if used[a] {
				g.imports[a] = path
			}
		}
		if g.usedMath {
			for _, d := range g.declarations {
				if g.names[d.ID] == "math" {
					return nil, &BindingError{Err: g.fail(d, d.Expression, "generated name math is reserved by unboundedLookahead")}
				}
				if g.declUsedMath[d.ID] {
					for _, param := range g.rules[d.ID].Parameters {
						if param.Name == "math" {
							return nil, &BindingError{Err: g.fail(d, d.Expression, "parameter math shadows math import required by unboundedLookahead")}
						}
					}
				}
			}
			if path, ok := options.Bindings.Imports["math"]; ok && path != "math" {
				return nil, &BindingError{Err: fmt.Errorf("unboundedLookahead reserves import math for the standard library")}
			}
			g.imports["math"] = "math"
		}
	}
	if options.Bindings != nil {
		if g.hasRecursion {
			m.RegisterName = prefix + "RegisterRules"
			if len(g.rules[selected.ID].Parameters) > 0 {
				m.RegisterParameters = ", entry p.Rule"
			}
			for _, d := range g.declarations {
				switch g.names[d.ID] {
				case "rules", "names", "generated", "name", "entry", "fmt", "string", "error", "nil":
					return nil, &BindingError{Err: g.fail(d, d.Expression, "generated name %s is reserved by recursive registration", g.names[d.ID])}
				}
				if g.names[d.ID] == m.RegisterName {
					return nil, &BindingError{Err: g.fail(d, d.Expression, "generated name collides with recursive registration entry point %s", m.RegisterName)}
				}
				if g.registeredHostRule(d.ID) || d.ID == selected.ID {
					body := call(g.names[d.ID], nil)
					if d.ID == selected.ID && len(g.rules[d.ID].Parameters) > 0 {
						body = "entry"
					}
					m.RecursiveRules = append(m.RecursiveRules, emitted{Name: g.names[d.ID], Body: body})
				}
			}
			for alias := range g.imports {
				if alias == m.RegisterName {
					return nil, &BindingError{Err: g.fail(selected, selected.Expression, "import alias %s collides with recursive registration entry point", alias)}
				}
				switch alias {
				case "string", "error", "nil":
					return nil, &BindingError{Err: g.fail(selected, selected.Expression, "import alias %s is reserved by recursive registration", alias)}
				}
			}
			if path, ok := options.Bindings.Imports["fmt"]; ok && path != "fmt" {
				return nil, &BindingError{Err: fmt.Errorf("recursive registration reserves import fmt for the standard library")}
			}
			g.imports["fmt"] = "fmt"
		}
	}

	keys := []string{}
	for a := range g.imports {
		keys = append(keys, a)
	}
	sort.Strings(keys)
	for _, a := range keys {
		m.Imports = append(m.Imports, emitted{Name: a, Body: strconv.Quote(g.imports[a])})
	}
	t, err := template.New("go").Parse(fileTemplate)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err = t.Execute(&out, m); err != nil {
		return nil, err
	}
	result, err := format.Source(out.Bytes())
	if err != nil {
		err = fmt.Errorf("generated Go: %w", err)
		if options.Bindings != nil {
			return nil, &BindingError{Err: err}
		}
		return nil, err
	}
	if checked != nil {
		checked(g)
	}
	return result, nil
}

// lookup indexes the immutable resolved graph once, including imported rules.
func (g *generator) lookup(id f.Identity) (*f.Declaration, bool) {
	if g.declarationIndex == nil {
		g.declarationIndex = map[f.Identity]*f.Declaration{}
		for _, d := range g.p.AllDeclarations {
			if _, exists := g.declarationIndex[d.ID]; !exists {
				g.declarationIndex[d.ID] = d
			}
		}
	}
	declaration, ok := g.declarationIndex[id]
	return declaration, ok
}

func walk(e *f.Expr, visit func(*f.Expr)) {
	visit(e)
	for _, c := range e.Children {
		walk(c, visit)
	}
}
func (g *generator) fail(d *f.Declaration, e *f.Expr, s string, args ...any) error {
	return codegenir.Fail(g.p, d, e, s, args...)
}
func expression(s string) bool { _, err := parser.ParseExpr(s); return err == nil }
func (g *generator) selector(d *f.Declaration) string {
	rel, _ := filepath.Rel(filepath.Dir(g.p.Files[0].Path), d.File)
	return filepath.ToSlash(rel) + "#" + d.Name
}
func (g *generator) resolveSelector(s string) (*f.Declaration, error) {
	var found *f.Declaration
	for _, d := range g.p.AllDeclarations {
		if s == g.selector(d) || s == d.Name {
			if found != nil {
				return nil, &BindingError{Err: fmt.Errorf("ambiguous binding declaration %q; use file.prosa#Name", s)}
			}
			found = d
		}
	}
	if found == nil {
		return nil, &BindingError{Err: fmt.Errorf("unknown binding declaration %q", s)}
	}
	return found, nil
}

// Validate checks host imports, operands, and literal expressions before grammar resolution.
func (b *Bindings) Validate() error {
	if b == nil {
		return nil
	}
	imports := make([]string, 0, len(b.Imports))
	for a := range b.Imports {
		imports = append(imports, a)
	}
	sort.Strings(imports)
	for _, a := range imports {
		path := b.Imports[a]
		if !token.IsIdentifier(a) || a == "_" || a == "p" || path == "" {
			return &BindingError{Err: fmt.Errorf("invalid or reserved binding import %q", a)}
		}
	}
	operands := make([]string, 0, len(b.Operands))
	for n := range b.Operands {
		operands = append(operands, n)
	}
	sort.Strings(operands)
	for _, n := range operands {
		o := b.Operands[n]
		if !token.IsIdentifier(n) || (o.Kind != "token" && o.Kind != "node") || !expression(o.Rule) {
			return &BindingError{Err: fmt.Errorf("invalid host operand %q: expected token/node and Go rule expression", n)}
		}
		if o.Pattern != "" {
			if o.Kind != "token" || !expression(o.Pattern) {
				return &BindingError{Err: fmt.Errorf("invalid host operand pattern %q: expected token kind and Go pattern expression", n)}
			}
		}
	}
	literals := make([]string, 0, len(b.Literals))
	for lit := range b.Literals {
		literals = append(literals, lit)
	}
	sort.Strings(literals)
	for _, lit := range literals {
		s := b.Literals[lit]
		if lit == "" || !expression(s) {
			return &BindingError{Err: fmt.Errorf("invalid literal binding %q", lit)}
		}
	}
	litPatterns := make([]string, 0, len(b.LiteralPatterns))
	for lit := range b.LiteralPatterns {
		litPatterns = append(litPatterns, lit)
	}
	sort.Strings(litPatterns)
	for _, lit := range litPatterns {
		s := b.LiteralPatterns[lit]
		if lit == "" || !expression(s) {
			return &BindingError{Err: fmt.Errorf("invalid literal pattern binding %q", lit)}
		}
	}
	if b.DefaultRules != nil {
		if b.DefaultRules.Lookahead < 0 {
			return &BindingError{Err: fmt.Errorf("defaultRules lookahead must be nonnegative")}
		}
		if _, err := choicePolicyExpr(b.DefaultRules.ChoicePolicy); err != nil {
			return &BindingError{Err: fmt.Errorf("defaultRules: %w", err)}
		}
		if b.DefaultRules.UnboundedLookahead && b.DefaultRules.Lookahead > 0 {
			return &BindingError{Err: fmt.Errorf("defaultRules: unboundedLookahead and lookahead > 0 are mutually exclusive")}
		}
		if b.DefaultRules.UnboundedLookahead && b.DefaultRules.ChoicePolicy == "longest" {
			return &BindingError{Err: fmt.Errorf("defaultRules: unboundedLookahead applies only to choicePolicy first")}
		}
		if b.DefaultRules.Lookahead > 0 && b.DefaultRules.ChoicePolicy == "longest" {
			return &BindingError{Err: fmt.Errorf("defaultRules: lookahead applies only to choicePolicy first")}
		}
	}
	return nil
}

func (g *generator) bind() error {
	b := g.options.Bindings
	if b == nil {
		return nil
	}
	if err := b.Validate(); err != nil {
		return err
	}
	bound := map[f.Identity]bool{}
	for name, r := range b.Rules {
		d, err := g.resolveSelector(name)
		if err != nil {
			return err
		}
		if bound[d.ID] {
			return &BindingError{Err: fmt.Errorf("duplicate binding for %s", name)}
		}
		bound[d.ID] = true
		if !isParserRuleKind(d.Kind) {
			return &BindingError{Err: g.fail(d, d.Expression, "rule binding requires node, anyof, expr, or root")}
		}
		if d.Kind == "expr" && r.Kind != "" {
			return &BindingError{Err: g.fail(d, d.Expression, "expr rule binding does not accept kind; declare operator kinds on expr operators")}
		}
		if d.Kind != "expr" && (r.Slot == "") != (r.Kind == "") {
			return &BindingError{Err: g.fail(d, d.Expression, "slot and kind must be supplied together")}
		}
		if err := g.anyofBindingError(d, r); err != nil {
			return err
		}
		for _, s := range []string{r.Slot, r.Kind, r.Guard} {
			if s != "" && !expression(s) {
				return &BindingError{Err: g.fail(d, d.Expression, "invalid Go binding expression %q", s)}
			}
		}
		if r.Lookahead < 0 {
			return &BindingError{Err: g.fail(d, d.Expression, "lookahead must be nonnegative")}
		}
		if _, err := choicePolicyExpr(r.ChoicePolicy); err != nil {
			return &BindingError{Err: g.fail(d, d.Expression, "%s", err)}
		}
		effPolicy := r.ChoicePolicy
		if effPolicy == "" {
			effPolicy = g.options.ChoicePolicy
		}
		if r.UnboundedLookahead && r.Lookahead > 0 {
			return &BindingError{Err: g.fail(d, d.Expression, "unboundedLookahead and lookahead > 0 are mutually exclusive")}
		}
		if r.UnboundedLookahead && effPolicy == "longest" {
			return &BindingError{Err: g.fail(d, d.Expression, "unboundedLookahead applies only to choicePolicy first")}
		}
		if r.Lookahead > 0 && effPolicy == "longest" && hasPolicyChoice(d) {
			return &BindingError{Err: g.fail(d, d.Expression, "lookahead applies only to choicePolicy first")}
		}
		seen := map[string]bool{}
		for _, p := range r.Parameters {
			if !token.IsIdentifier(p.Name) || token.Lookup(p.Name).IsKeyword() || seen[p.Name] || !expression(p.Type) {
				return &BindingError{Err: g.fail(d, d.Expression, "invalid parameter %q", p.Name)}
			}
			seen[p.Name] = true
		}
		if len(r.Arguments) != len(r.Parameters) {
			return &BindingError{Err: g.fail(d, d.Expression, "arguments must match parameters for calls to this rule")}
		}
		for _, a := range r.Arguments {
			if !expression(a) {
				return &BindingError{Err: g.fail(d, d.Expression, "invalid call argument %q", a)}
			}
		}
		g.rules[d.ID] = r
	}
	if b.DefaultRules != nil {
		dr := b.DefaultRules
		drEffPolicy := dr.ChoicePolicy
		if drEffPolicy == "" {
			drEffPolicy = g.options.ChoicePolicy
		}
		if dr.UnboundedLookahead && drEffPolicy == "longest" {
			return &BindingError{Err: fmt.Errorf("defaultRules: unboundedLookahead applies only to choicePolicy first")}
		}
		for i := range g.p.ValidationDeclarations {
			d := &g.p.ValidationDeclarations[i]
			if !isParserRuleKind(d.Kind) || bound[d.ID] {
				continue
			}
			rb := RuleBinding{
				Lookahead:          dr.Lookahead,
				UnboundedLookahead: dr.UnboundedLookahead,
				ChoicePolicy:       dr.ChoicePolicy,
			}
			effPolicy := rb.ChoicePolicy
			if effPolicy == "" {
				effPolicy = g.options.ChoicePolicy
			}
			if rb.Lookahead > 0 && effPolicy == "longest" && hasPolicyChoice(d) {
				return &BindingError{Err: g.fail(d, d.Expression, "defaultRules lookahead applies only to choicePolicy first")}
			}
			if d.Kind == "expr" || !dr.Transparent {
				rb.Slot = strconv.Quote(dr.SlotPrefix + d.FlatName)
				if d.Kind != "expr" {
					rb.Kind = strconv.Quote(dr.KindPrefix + d.FlatName)
				}
			}
			if err := g.anyofBindingError(d, rb); err != nil {
				return err
			}
			g.rules[d.ID] = rb
			g.autoBound[d.ID] = true
		}
	}
	return nil
}

func (g *generator) emitExprRule(d *f.Declaration, rule *codegenir.Rule, b RuleBinding) string {
	slot := strconv.Quote(d.FlatName)
	kindPrefix := ""
	if g.options.Bindings != nil {
		if g.options.Bindings.DefaultRules != nil && g.autoBound[d.ID] {
			kindPrefix = g.options.Bindings.DefaultRules.KindPrefix
			slot = strconv.Quote(g.options.Bindings.DefaultRules.SlotPrefix + d.FlatName)
		}
		if b.Slot != "" {
			slot = b.Slot
		}
	}
	atom := g.emitExpr(rule.Expr.Atom, b)
	parts := []string{slot, atom}
	for _, op := range rule.Expr.Operators {
		var form string
		switch op.Form {
		case codegenir.OpPrefix:
			form = "p.Prefix"
		case codegenir.OpInfix:
			form = "p.Infix"
		case codegenir.OpPostfix:
			form = "p.Postfix"
		}
		match := g.emitTokenPredicate(op.Match)
		fields := []string{
			"Form: " + form,
			"Match: " + match,
			"Power: " + strconv.Itoa(op.Power),
		}
		if op.Form == codegenir.OpInfix {
			assoc := "p.Left"
			switch op.Assoc {
			case codegenir.AssocRight:
				assoc = "p.Right"
			case codegenir.AssocNonAssoc:
				assoc = "p.NonAssoc"
			}
			fields = append(fields, "Assoc: "+assoc)
		}
		fields = append(fields, "Kind: "+strconv.Quote(kindPrefix+op.OpKind))
		if op.Form == codegenir.OpPostfix && op.Tail != nil {
			fields = append(fields, "Tail: "+g.emitExpr(op.Tail, b))
		}
		parts = append(parts, "p.Operator{"+strings.Join(fields, ", ")+"}")
	}
	return call("p.Expr", parts)
}

func (g *generator) emitTokenPredicate(pred codegenir.TokenPredicate) string {
	switch pred.Kind {
	case codegenir.PredicateTokenRef:
		if pred.Ref.External {
			return g.options.Bindings.Operands[pred.Ref.Identity.Name].Pattern
		}
		return fmt.Sprintf("p.Kind(%q)", pred.Ref.FlatName)
	case codegenir.PredicateLiteral:
		if g.options.Bindings != nil && g.options.Bindings.LiteralPatterns[pred.Literal] != "" {
			return g.options.Bindings.LiteralPatterns[pred.Literal]
		}
		return fmt.Sprintf("p.Word(%q)", pred.Literal)
	}
	panic("validated token predicate: " + pred.Kind)
}

func choicePolicyExpr(policy string) (string, error) {
	p, err := codegenir.ValidateChoicePolicy(codegenir.ChoicePolicy(policy))
	if err != nil {
		return "", err
	}
	switch p {
	case codegenir.ChoiceFirst:
		return "p.First", nil
	case codegenir.ChoiceLongest:
		return "p.Longest", nil
	default:
		return "", fmt.Errorf("invalid choice policy %q: expected first or longest", policy)
	}
}

func (g *generator) registeredHostRule(id f.Identity) bool {
	if g.recursive[id] {
		return true
	}
	if !g.hasRecursion {
		return false
	}
	d, ok := g.lookup(id)
	if !ok || !isParserRuleKind(d.Kind) {
		return false
	}
	b := g.rules[id]
	return len(b.Parameters) == 0 && len(b.Arguments) == 0
}

func call(s string, parts []string) string { return s + "(" + strings.Join(parts, ", ") + ")" }

func (g *generator) emitExpr(e *codegenir.Expr, b RuleBinding) string {
	return g.emitExprWithRecovery(e, b, nil)
}

func (g *generator) emitExprWithRecovery(e *codegenir.Expr, b RuleBinding, sites map[*f.Expr]bool) string {
	if e.Kind == codegenir.ExprLookaheadPos || e.Kind == codegenir.ExprLookaheadNeg {
		pats := make([]string, len(e.Predicates))
		for i, pred := range e.Predicates {
			pats[i] = g.emitTokenPredicate(pred)
		}
		if e.Kind == codegenir.ExprLookaheadPos {
			if len(pats) == 1 {
				return fmt.Sprintf("p.At(%s)", pats[0])
			}
			arms := make([]string, len(pats))
			for i, pat := range pats {
				arms[i] = fmt.Sprintf("p.At(%s)", pat)
			}
			return fmt.Sprintf("p.Choose(p.ChoiceSpec{}, %s)", strings.Join(arms, ", "))
		}
		if len(pats) == 1 {
			return fmt.Sprintf("p.Not(%s)", pats[0])
		}
		arms := make([]string, len(pats))
		for i, pat := range pats {
			arms[i] = fmt.Sprintf("p.Not(%s)", pat)
		}
		return call("p.Seq", arms)
	}
	children := make([]string, len(e.Children))
	for i, c := range e.Children {
		children[i] = g.emitExprWithRecovery(c, b, sites)
	}
	switch e.Kind {
	case codegenir.ExprRef:
		r := e.Ref
		if r.External {
			return g.options.Bindings.Operands[r.Identity.Name].Rule
		}
		if r.Kind == codegenir.SymbolToken {
			return fmt.Sprintf("p.Tok(p.Kind(%q))", r.FlatName)
		}
		if g.options.Bindings == nil || g.registeredHostRule(r.Identity) {
			return fmt.Sprintf("p.Ref(%q)", g.names[r.Identity])
		}
		return call(g.names[r.Identity], g.rules[r.Identity].Arguments)
	case codegenir.ExprLiteral:
		if g.options.Bindings != nil && g.options.Bindings.Literals[e.Literal] != "" {
			return g.options.Bindings.Literals[e.Literal]
		}
		return fmt.Sprintf("p.Tok(p.Word(%q))", e.Literal)
	case codegenir.ExprChoice:
		if len(children) == 1 {
			return children[0]
		}
		if e.Choice != nil && e.Choice.UnboundedLookahead {
			g.usedMath = true
			g.declUsedMath[g.currentDecl] = true
			return fmt.Sprintf("p.Choose(p.ChoiceSpec{Policy:p.First, Lookahead:math.MaxInt}, %s)", strings.Join(children, ", "))
		}
		policyExpr, _ := choicePolicyExpr(string(e.Choice.Policy))
		return fmt.Sprintf("p.Choose(p.ChoiceSpec{Policy:%s, Lookahead:%d}, %s)", policyExpr, e.Choice.Lookahead, strings.Join(children, ", "))
	case codegenir.ExprSequence:
		return call("p.Seq", children)
	case codegenir.ExprOptional:
		if b.UnboundedLookahead {
			g.usedMath = true
			g.declUsedMath[g.currentDecl] = true
			return fmt.Sprintf("p.Opt(p.Choose(p.ChoiceSpec{Policy:p.First, Lookahead:math.MaxInt}, %s))", children[0])
		}
		return call("p.Opt", children)
	case codegenir.ExprZeroOrMore:
		if b.UnboundedLookahead {
			g.usedMath = true
			g.declUsedMath[g.currentDecl] = true
			return fmt.Sprintf("p.Many(p.Choose(p.ChoiceSpec{Policy:p.First, Lookahead:math.MaxInt}, %s))", children[0])
		}
		return call("p.Many", children)
	case codegenir.ExprOneOrMore:
		if b.UnboundedLookahead {
			g.usedMath = true
			g.declUsedMath[g.currentDecl] = true
			return fmt.Sprintf("p.Seq(%s, p.Many(p.Choose(p.ChoiceSpec{Policy:p.First, Lookahead:math.MaxInt}, %s)))", children[0], children[0])
		}
		return "p.Seq(" + children[0] + ", p.Many(" + children[0] + "))"
	case codegenir.ExprExact:
		parts := make([]string, e.Count)
		for i := range parts {
			parts[i] = children[0]
		}
		return call("p.Seq", parts)
	case codegenir.ExprCapture:
		binding := fmt.Sprintf("p.Bind(%q, %s)", e.CaptureName, children[0])
		if e.Source != nil && sites[e.Source] {
			return fmt.Sprintf("recoverCapture(%q, %s)", e.CaptureName, binding)
		}
		return binding
	}
	panic("validated lowered expression: " + e.Kind)
}
func (g *generator) class(e *f.Expr) string {
	var c []string
	for _, ch := range e.Children {
		c = append(c, g.class(ch))
	}
	switch e.Kind {
	case f.ReferenceExpr:
		return g.names[e.Reference.Identity] + "()"
	case f.Literal, f.Scalar:
		g.usedCore = true
		return "core.RuneSet(" + strconv.Quote(e.Text) + ")"
	case f.Range:
		g.usedCore = true
		return fmt.Sprintf("core.RuneRange(%s, %s)", strconv.QuoteRune([]rune(e.Children[0].Text)[0]), strconv.QuoteRune([]rune(e.Children[1].Text)[0]))
	case f.UnicodeClass:
		g.usedCore = true
		g.usedUnicode = true
		return "core.UnicodeTables(unicode." + e.Text + ")"
	case f.Complement:
		return "(" + c[0] + ").Not()"
	case f.Fold:
		g.usedProsaFold = true
		return "prosaFold(" + c[0] + ")"
	case f.ASCIIFold:
		g.usedProsaASCIIFold = true
		return "prosaASCIIFold(" + c[0] + ")"
	case f.Choice:
		s := c[0]
		for _, v := range c[1:] {
			s = "(" + s + ").Or(" + v + ")"
		}
		return s
	default:
		return c[0]
	}
}
func (g *generator) lex(e *f.Expr) string {
	if e.Kind == f.Exact {
		n, _ := strconv.Atoi(e.Count)
		if n == 0 {
			g.usedProsaEmptyLex = true
			return "prosaEmptyLex()"
		}
	}
	if e.Kind == f.InlineClass {
		g.usedCore = true
		return "core.Rune(" + g.class(e.Children[0]) + ")"
	}
	if (e.Kind == f.Fold || e.Kind == f.ASCIIFold) && e.Children[0].Kind != f.Literal {
		g.usedCore = true
		return "core.Rune(" + g.class(e) + ")"
	}
	if e.Kind == f.ASCIIFold && e.Children[0].Kind == f.Literal {
		if e.Children[0].Text == "" {
			g.usedProsaEmptyLex = true
			return "prosaEmptyLex()"
		}
		g.usedCore = true
		segs := splitASCIIFoldLiteral(e.Children[0].Text)
		parts := make([]string, 0, len(segs))
		for _, seg := range segs {
			if seg.pair != "" {
				parts = append(parts, "core.Rune(core.RuneSet("+strconv.Quote(seg.pair)+"))")
			} else {
				parts = append(parts, "core.Literal("+strconv.Quote(seg.literal)+")")
			}
		}
		if len(parts) == 1 {
			return parts[0]
		}
		return call("core.Sequence", parts)
	}
	var c []string
	for _, ch := range e.Children {
		c = append(c, g.lex(ch))
	}
	switch e.Kind {
	case f.ReferenceExpr:
		d, _ := g.lookup(e.Reference.Identity)
		s := g.names[d.ID] + "()"
		if d.Kind == "class" {
			g.usedCore = true
			s = "core.Rune(" + s + ")"
		}
		return s
	case f.Literal:
		if e.Text == "" {
			g.usedProsaEmptyLex = true
			return "prosaEmptyLex()"
		}
		g.usedCore = true
		return "core.Literal(" + strconv.Quote(e.Text) + ")"
	case f.Fold:
		if e.Children[0].Kind == f.Literal {
			if e.Children[0].Text == "" {
				g.usedProsaEmptyLex = true
				return "prosaEmptyLex()"
			}
			g.usedCore = true
			return "core.LiteralIgnoreCase(" + strconv.Quote(e.Children[0].Text) + ")"
		}
		g.usedCore = true
		return "core.Rune(" + g.class(e) + ")"
	case f.Optional:
		g.usedCore = true
		return call("core.Optional", c)
	case f.ZeroOrMore:
		g.usedCore = true
		return call("core.ZeroOrMore", c)
	case f.OneOrMore:
		g.usedCore = true
		return call("core.OneOrMore", c)
	case f.Exact:
		g.usedCore = true
		n, _ := strconv.Atoi(e.Count)
		return fmt.Sprintf("core.Repeat(%s, %s, %s)", c[0], strconv.Itoa(n), strconv.Itoa(n))
	case f.Choice:
		if len(c) == 1 {
			return c[0]
		}
		g.usedCore = true
		return call("core.Choice", c)
	case f.Sequence:
		if len(c) == 1 {
			return c[0]
		}
		g.usedCore = true
		return call("core.Sequence", c)
	default:
		return c[0]
	}
}
