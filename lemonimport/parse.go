package lemonimport

import (
	"fmt"
	"sort"
	"strings"
)

// ParseOptions configures Lemon preprocessing and source attribution.
type ParseOptions struct {
	Filename string
	Defines  []string
}

// Parse parses a Lemon (.y) grammar with no preprocessor symbols defined.
func Parse(input string) (*Grammar, error) {
	return ParseWithOptions(input, ParseOptions{})
}

// ParseWithOptions parses a Lemon (.y) grammar with optional filename and -D defines.
func ParseWithOptions(input string, opts ParseOptions) (*Grammar, error) {
	file := opts.Filename
	if file == "" {
		file = "<input>"
	}
	defMap := make(map[string]bool, len(opts.Defines))
	var sortedDefs []string
	for _, d := range opts.Defines {
		d = strings.TrimSpace(d)
		if d == "" {
			return nil, fmt.Errorf("empty -D macro name")
		}
		if !isValidLemonIdent(d) {
			return nil, fmt.Errorf("invalid -D macro name %q", d)
		}
		if !defMap[d] {
			defMap[d] = true
			sortedDefs = append(sortedDefs, d)
		}
	}
	sort.Strings(sortedDefs)

	toks, err := lexAndPreprocess(file, input, defMap)
	if err != nil {
		return nil, err
	}

	g := &Grammar{
		Filename:    file,
		Defines:     sortedDefs,
		SymOrder:    map[string]int{},
		ClassByName: map[string]*TokenClassDecl{},
		FallbackMap: map[string]string{},
		ByName:      map[string]*Production{},
	}

	p := &lemonParser{
		file:          file,
		toks:          toks,
		g:             g,
		declaredTok:   map[string]bool{},
		declaredPrec:  map[string]Pos{},
		declaredClass: map[string]Pos{},
	}
	if err := p.parseAll(); err != nil {
		return nil, err
	}
	if err := p.validatePostParse(); err != nil {
		return nil, err
	}
	return g, nil
}

type lemonParser struct {
	file          string
	toks          []lexToken
	pos           int
	g             *Grammar
	nextSymSeq    int
	declaredTok   map[string]bool
	declaredPrec  map[string]Pos
	declaredClass map[string]Pos
}

func (p *lemonParser) peek() lexToken {
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *lemonParser) peekAt(off int) lexToken {
	if p.pos+off >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos+off]
}

func (p *lemonParser) next() lexToken {
	t := p.peek()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *lemonParser) recordSymbolSeen(name string) {
	if name == "" || name == "error" || name == "$eof" {
		return
	}
	if p.g.SymOrder == nil {
		p.g.SymOrder = make(map[string]int)
	}
	if _, ok := p.g.SymOrder[name]; !ok {
		p.nextSymSeq++
		p.g.SymOrder[name] = p.nextSymSeq
	}
}

func (p *lemonParser) recordToken(name string, pos Pos) {
	p.recordSymbolSeen(name)
	if !p.declaredTok[name] {
		p.declaredTok[name] = true
		p.g.Tokens = append(p.g.Tokens, TokenDecl{Name: name, Pos: pos})
	}
}

func (p *lemonParser) parseAll() error {
	for p.peek().kind != tokEOF {
		t := p.peek()
		if t.kind == tokDirective {
			if err := p.parseDirective(); err != nil {
				return err
			}
			continue
		}
		if t.kind == tokIdent {
			if err := p.parseRule(); err != nil {
				return err
			}
			continue
		}
		return newSourceError(t.pos, "unexpected token %q at top level", t.text)
	}
	if len(p.g.Productions) == 0 {
		return newSourceError(Pos{File: p.file, Line: 1, Col: 1}, "grammar contains no productions")
	}
	return nil
}

func (p *lemonParser) parseBracedOrIdentArg(dir string, dirPos Pos) (string, error) {
	t := p.peek()
	switch t.kind {
	case tokIdent:
		p.next()
		return t.text, nil
	case tokCodeBlock:
		p.next()
		name, ok := trimSingleIdentFromBlock(t.text)
		if !ok {
			return "", newSourceError(t.pos, "%s braced argument must be a valid identifier", dir)
		}
		return name, nil
	default:
		return "", newSourceError(dirPos, "%s expects identifier or {identifier}", dir)
	}
}

func (p *lemonParser) parseDirective() error {
	dt := p.next()
	dir := dt.text

	switch dir {
	case "%start_symbol":
		name, err := p.parseBracedOrIdentArg(dir, dt.pos)
		if err != nil {
			return err
		}
		if name == "error" {
			return newSourceError(dt.pos, "%s cannot select built-in error symbol", dir)
		}
		if p.peek().kind == tokDot {
			return newSourceError(p.peek().pos, "unexpected '.' after %s %s; Lemon %%start_symbol is undotted", dir, name)
		}
		p.recordSymbolSeen(name)
		p.g.Start = name
		p.g.StartPos = dt.pos
		return nil

	case "%left", "%right", "%nonassoc":
		assoc := PrecLeft
		if dir == "%right" {
			assoc = PrecRight
		} else if dir == "%nonassoc" {
			assoc = PrecNonAssoc
		}
		var syms []string
		for {
			t := p.peek()
			if t.kind == tokDot {
				p.next()
				break
			}
			if t.kind != tokIdent {
				return newSourceError(t.pos, "expected terminal or '.' in %s directive, got %q", dir, t.text)
			}
			p.next()
			if t.text == "error" {
				return newSourceError(t.pos, "built-in error symbol cannot appear in %s", dir)
			}
			if prevPos, dup := p.declaredPrec[t.text]; dup {
				return newSourceError(t.pos, "precedence already declared for %q at %s", t.text, prevPos.format(p.file))
			}
			p.declaredPrec[t.text] = t.pos
			p.recordToken(t.text, t.pos)
			syms = append(syms, t.text)
		}
		if len(syms) == 0 {
			return newSourceError(dt.pos, "%s directive requires at least one terminal", dir)
		}
		p.g.Precedence = append(p.g.Precedence, PrecTier{
			Level:   len(p.g.Precedence) + 1,
			Assoc:   assoc,
			Symbols: syms,
			Pos:     dt.pos,
		})
		return nil

	case "%token_class":
		ct := p.peek()
		if ct.kind != tokIdent {
			return newSourceError(ct.pos, "expected token class name after %%token_class, got %q", ct.text)
		}
		p.next()
		if ct.text == "error" {
			return newSourceError(ct.pos, "built-in error symbol cannot name %%token_class")
		}
		if prev, exists := p.declaredClass[ct.text]; exists {
			return newSourceError(ct.pos, "duplicate %%token_class %q (previously declared at %s)", ct.text, prev.format(p.file))
		}
		var members []string
		for {
			t := p.peek()
			if t.kind == tokDot {
				p.next()
				break
			}
			if t.kind == tokPipe && len(members) > 0 {
				p.next()
				t = p.peek()
				if t.kind != tokIdent {
					return newSourceError(t.pos, "expected terminal after '|' in %%token_class %s, got %q", ct.text, t.text)
				}
			}
			if t.kind != tokIdent {
				return newSourceError(t.pos, "expected terminal or '.' in %%token_class %s, got %q", ct.text, t.text)
			}
			p.next()
			if t.text == "error" {
				return newSourceError(t.pos, "built-in error symbol cannot appear in %%token_class %s", ct.text)
			}
			p.recordToken(t.text, t.pos)
			members = append(members, t.text)
		}
		if len(members) == 0 {
			return newSourceError(dt.pos, "%%token_class %s requires at least one member terminal", ct.text)
		}
		p.recordSymbolSeen(ct.text)
		p.declaredClass[ct.text] = dt.pos
		decl := TokenClassDecl{Name: ct.text, Members: members, Pos: dt.pos}
		p.g.TokenClasses = append(p.g.TokenClasses, decl)
		p.g.ClassByName[ct.text] = &p.g.TokenClasses[len(p.g.TokenClasses)-1]
		return nil

	case "%fallback":
		tt := p.peek()
		if tt.kind != tokIdent {
			return newSourceError(tt.pos, "expected fallback target terminal after %%fallback, got %q", tt.text)
		}
		p.next()
		if tt.text == "error" {
			return newSourceError(tt.pos, "built-in error symbol cannot be %%fallback target")
		}
		p.recordToken(tt.text, tt.pos)
		var srcs []string
		for {
			t := p.peek()
			if t.kind == tokDot {
				p.next()
				break
			}
			if t.kind != tokIdent {
				return newSourceError(t.pos, "expected source terminal or '.' in %%fallback %s, got %q", tt.text, t.text)
			}
			p.next()
			if t.text == "error" {
				return newSourceError(t.pos, "built-in error symbol cannot appear in %%fallback")
			}
			if t.text == tt.text {
				return newSourceError(t.pos, "terminal %q cannot fall back to itself", t.text)
			}
			if prev, exists := p.g.FallbackMap[t.text]; exists {
				return newSourceError(t.pos, "terminal %q already has %%fallback target %q", t.text, prev)
			}
			p.recordToken(t.text, t.pos)
			p.g.FallbackMap[t.text] = tt.text
			srcs = append(srcs, t.text)
		}
		if len(srcs) == 0 {
			return newSourceError(dt.pos, "%%fallback %s requires at least one source terminal", tt.text)
		}
		p.g.Fallbacks = append(p.g.Fallbacks, FallbackDecl{
			Target:  tt.text,
			Sources: srcs,
			Pos:     dt.pos,
		})
		return nil

	case "%token":
		count := 0
		for {
			t := p.peek()
			if t.kind == tokDot {
				p.next()
				break
			}
			if t.kind != tokIdent {
				return newSourceError(t.pos, "expected terminal or '.' in %%token directive, got %q", t.text)
			}
			p.next()
			if t.text == "error" {
				return newSourceError(t.pos, "built-in error symbol cannot be declared via %%token")
			}
			p.recordToken(t.text, t.pos)
			count++
		}
		if count == 0 {
			return newSourceError(dt.pos, "%%token directive requires at least one terminal")
		}
		p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Line: dt.pos.Line, Col: dt.pos.Col})
		return nil

	case "%token_type", "%default_type", "%default_destructor", "%token_destructor",
		"%extra_argument", "%extra_context", "%include", "%code",
		"%syntax_error", "%parse_accept", "%parse_failure", "%stack_overflow":
		bt := p.peek()
		if bt.kind != tokCodeBlock {
			return newSourceError(dt.pos, "%s expects { ... } block", dir)
		}
		p.next()
		p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Line: dt.pos.Line, Col: dt.pos.Col})
		return nil

	case "%type", "%destructor":
		st := p.peek()
		if st.kind != tokIdent {
			return newSourceError(st.pos, "%s expects symbol name before { ... }", dir)
		}
		p.next()
		p.recordSymbolSeen(st.text)
		bt := p.peek()
		if bt.kind != tokCodeBlock {
			return newSourceError(bt.pos, "%s %s expects { ... } block", dir, st.text)
		}
		p.next()
		p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Symbol: st.text, Line: dt.pos.Line, Col: dt.pos.Col})
		return nil

	case "%realloc", "%free":
		var name string
		t := p.peek()
		switch t.kind {
		case tokQuoted:
			p.next()
			name = t.text[1 : len(t.text)-1]
			if !isValidLemonIdent(name) {
				return newSourceError(t.pos, "%s quoted argument must be a valid identifier", dir)
			}
		case tokCodeBlock, tokIdent:
			var err error
			name, err = p.parseBracedOrIdentArg(dir, dt.pos)
			if err != nil {
				return err
			}
		default:
			return newSourceError(dt.pos, "%s expects a bare, braced, or quoted identifier", dir)
		}
		if p.peek().kind == tokDot {
			return newSourceError(p.peek().pos, "unexpected '.' after %s %s; Lemon allocator declarations are undotted", dir, name)
		}
		p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Symbol: name, Line: dt.pos.Line, Col: dt.pos.Col})
		return nil

	case "%name", "%token_prefix":
		name, err := p.parseBracedOrIdentArg(dir, dt.pos)
		if err != nil {
			return err
		}
		p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Symbol: name, Line: dt.pos.Line, Col: dt.pos.Col})
		return nil

	case "%stack_size":
		t := p.peek()
		switch t.kind {
		case tokNumber:
			p.next()
			p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Symbol: t.text, Line: dt.pos.Line, Col: dt.pos.Col})
			return nil
		case tokCodeBlock:
			p.next()
			val := strings.TrimSpace(t.text)
			if val == "" {
				return newSourceError(t.pos, "%s expects non-empty size", dir)
			}
			p.g.Directives = append(p.g.Directives, DirectiveRef{Name: dir, Symbol: val, Line: dt.pos.Line, Col: dt.pos.Col})
			return nil
		default:
			return newSourceError(dt.pos, "%s expects integer or {integer}", dir)
		}

	default:
		// Includes %wildcard and any other unsupported syntax-affecting directive.
		return newSourceError(dt.pos, "unsupported Lemon directive %s", dir)
	}
}

func (p *lemonParser) parseOptionalAlias() (string, bool, error) {
	if p.peek().kind != tokLParen {
		return "", false, nil
	}
	lp := p.next()
	at := p.peek()
	if at.kind != tokIdent && at.kind != tokNumber {
		return "", false, newSourceError(at.pos, "expected alias identifier inside (...), got %q", at.text)
	}
	p.next()
	rp := p.peek()
	if rp.kind != tokRParen {
		return "", false, newSourceError(lp.pos, "unterminated symbol alias (...)")
	}
	p.next()
	p.g.StrippedAliases++
	return at.text, true, nil
}

func (p *lemonParser) parseRule() error {
	lhsTok := p.next()
	if lhsTok.text == "error" {
		return newSourceError(lhsTok.pos, "built-in error symbol cannot be a production LHS")
	}
	if _, _, err := p.parseOptionalAlias(); err != nil {
		return err
	}
	arrow := p.peek()
	if arrow.kind != tokArrow {
		return newSourceError(arrow.pos, "expected '::=' after production LHS %q, got %q", lhsTok.text, arrow.text)
	}
	p.next()
	p.recordSymbolSeen(lhsTok.text)

	prod := p.g.ByName[lhsTok.text]
	if prod == nil {
		prod = &Production{Name: lhsTok.text, Line: lhsTok.pos.Line, Col: lhsTok.pos.Col}
		p.g.ByName[lhsTok.text] = prod
		p.g.Productions = append(p.g.Productions, prod)
	}

	var syms []RHSSymbol
	for {
		t := p.peek()
		if t.kind == tokDot {
			p.next()
			break
		}
		if t.kind != tokIdent {
			return newSourceError(t.pos, "expected RHS symbol or '.' in production %s, got %q", lhsTok.text, t.text)
		}
		p.next()
		firstSym := t
		if p.peek().kind == tokPipe {
			p.recordSymbolSeen(firstSym.text)
			members := []string{firstSym.text}
			for p.peek().kind == tokPipe {
				pipeTok := p.next()
				nt := p.peek()
				if nt.kind != tokIdent {
					return newSourceError(pipeTok.pos, "expected terminal after '|' in multiterminal")
				}
				p.next()
				p.recordSymbolSeen(nt.text)
				members = append(members, nt.text)
			}
			alias, _, err := p.parseOptionalAlias()
			if err != nil {
				return err
			}
			syms = append(syms, RHSSymbol{
				Members: members,
				Alias:   alias,
				Pos:     firstSym.pos,
			})
			continue
		}

		alias, _, err := p.parseOptionalAlias()
		if err != nil {
			return err
		}
		p.recordSymbolSeen(firstSym.text)
		syms = append(syms, RHSSymbol{
			Name:  firstSym.text,
			Alias: alias,
			Pos:   firstSym.pos,
		})
	}

	alt := Alternative{
		Symbols: syms,
		Line:    lhsTok.pos.Line,
		Col:     lhsTok.pos.Col,
	}

	// Lemon allows an optional precedence annotation and action in either order.
	for {
		switch p.peek().kind {
		case tokLBrack:
			lb := p.next()
			if alt.Prec != "" {
				return newSourceError(lb.pos, "duplicate precedence annotation")
			}
			pt := p.peek()
			if pt.kind != tokIdent {
				return newSourceError(pt.pos, "expected precedence token inside [...], got %q", pt.text)
			}
			p.next()
			rb := p.peek()
			if rb.kind != tokRBrack {
				return newSourceError(lb.pos, "unterminated precedence annotation [...]")
			}
			p.next()
			p.recordSymbolSeen(pt.text)
			alt.Prec = pt.text
			alt.PrecPos = pt.pos
		case tokCodeBlock:
			action := p.next()
			if alt.HasAction {
				return newSourceError(action.pos, "duplicate action block")
			}
			alt.HasAction = true
			p.g.StrippedActions++
		default:
			prod.Alternatives = append(prod.Alternatives, alt)
			return nil
		}
	}
}

func (p *lemonParser) validatePostParse() error {
	// Ensure no terminal/%token_class collides with a production LHS.
	for _, prod := range p.g.Productions {
		pos := Pos{File: p.file, Line: prod.Line, Col: prod.Col}
		if p.declaredTok[prod.Name] {
			return newSourceError(pos, "production LHS %q collides with declared terminal", prod.Name)
		}
		if prev, isClass := p.declaredClass[prod.Name]; isClass {
			return newSourceError(pos, "production LHS %q collides with %%token_class declared at %s", prod.Name, prev.format(p.file))
		}
	}

	// Check %token_class members do not reference nonterminals or other classes.
	for _, tc := range p.g.TokenClasses {
		for _, m := range tc.Members {
			if p.g.ByName[m] != nil {
				return newSourceError(tc.Pos, "%%token_class %s member %q cannot be a nonterminal", tc.Name, m)
			}
			if _, isClass := p.declaredClass[m]; isClass {
				return newSourceError(tc.Pos, "%%token_class %s member %q cannot be another %%token_class", tc.Name, m)
			}
		}
	}

	// Check %fallback cycle freedom (nonterminal/class collision already covered
	// because recordToken added them to declaredTok).
	for src := range p.g.FallbackMap {
		seen := map[string]bool{src: true}
		cur := p.g.FallbackMap[src]
		for cur != "" {
			if seen[cur] {
				var errPos Pos
				for _, fb := range p.g.Fallbacks {
					if fb.Target == cur {
						errPos = fb.Pos
						break
					}
				}
				return newSourceError(errPos, "cyclic %%fallback declaration involving %q", cur)
			}
			seen[cur] = true
			cur = p.g.FallbackMap[cur]
		}
	}

	// Validate RHS symbol kinds, inline multiterminals, and [TOKEN] overrides.
	for _, prod := range p.g.Productions {
		for _, alt := range prod.Alternatives {
			if alt.Prec != "" {
				if alt.Prec == "error" || p.g.ByName[alt.Prec] != nil || p.g.ClassByName[alt.Prec] != nil {
					return newSourceError(alt.PrecPos, "explicit precedence [%s] must name a terminal with declared precedence", alt.Prec)
				}
				if _, ok := p.declaredPrec[alt.Prec]; !ok {
					return newSourceError(alt.PrecPos, "explicit precedence [%s] references terminal without declared precedence", alt.Prec)
				}
			}
			for _, sym := range alt.Symbols {
				if len(sym.Members) > 0 {
					for _, m := range sym.Members {
						if m == "error" {
							return newSourceError(sym.Pos, "built-in error symbol cannot appear inside multiterminal")
						}
						if p.g.ByName[m] != nil {
							return newSourceError(sym.Pos, "multiterminal member %q cannot be a nonterminal", m)
						}
						if p.g.ClassByName[m] != nil {
							return newSourceError(sym.Pos, "multiterminal member %q cannot be a %%token_class", m)
						}
						p.recordToken(m, sym.Pos)
					}
					continue
				}
				name := sym.Name
				if name == "error" || p.g.ByName[name] != nil || p.g.ClassByName[name] != nil || p.declaredTok[name] {
					continue
				}
				// In standard Lemon, undeclared identifiers starting with an uppercase
				// ASCII letter are implicit terminals; undefined lowercase symbols fail closed.
				if name[0] >= 'A' && name[0] <= 'Z' {
					p.recordToken(name, sym.Pos)
					continue
				}
				return newSourceError(sym.Pos, "undefined nonterminal %q", name)
			}
		}
	}

	return nil
}
