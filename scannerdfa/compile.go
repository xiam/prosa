package scannerdfa

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/xiam/leafkit/tree"
	f "github.com/xiam/prosa/fragments"
)

// CompileProgram collects the ordered matcher list directly from a linked
// fragments.Program (named token and skip matchers in declaration order,
// followed by reachable inline literals) and compiles them into a flat
// deterministic byte-level DFA table.
func CompileProgram(p *f.Program, opts Options) (*Table, error) {
	if p == nil {
		return nil, fmt.Errorf("scannerdfa: nil program")
	}
	cfg, err := opts.withDefaults()
	if err != nil {
		return nil, err
	}

	declsByID := make(map[f.Identity]*f.Declaration, len(p.AllDeclarations))
	for _, d := range p.AllDeclarations {
		declsByID[d.ID] = d
	}

	type literalRef struct {
		text string
		file string
		span tree.Span
	}
	visited := make(map[f.Identity]bool)
	literalSet := make(map[string]bool)
	var literals []literalRef

	var walkExpr func(*f.Expr, func(*f.Expr))
	walkExpr = func(e *f.Expr, fn func(*f.Expr)) {
		if e == nil {
			return
		}
		fn(e)
		for _, c := range e.Children {
			walkExpr(c, fn)
		}
	}

	var visit func(*f.Declaration)
	visit = func(d *f.Declaration) {
		if d == nil || visited[d.ID] {
			return
		}
		visited[d.ID] = true
		walkExpr(d.Expression, func(e *f.Expr) {
			if e.Reference != nil && !e.Reference.External {
				if dep, ok := declsByID[e.Reference.Identity]; ok {
					visit(dep)
				}
			}
			if isParserRuleKind(d.Kind) && e.Kind == f.Literal && !literalSet[e.Text] {
				literalSet[e.Text] = true
				literals = append(literals, literalRef{text: e.Text, file: d.File, span: e.Span})
			}
		})
	}

	if p.Selected == nil {
		if len(p.Files) > 0 {
			entryPath := p.Files[0].Path
			for _, d := range p.AllDeclarations {
				if d.File == entryPath {
					visit(d)
				}
			}
		} else {
			for _, d := range p.AllDeclarations {
				visit(d)
			}
		}
	} else {
		visit(p.Selected)
		if p.Language != "" {
			for _, d := range p.AllDeclarations {
				if d.Active && (d.Kind == "token" || d.Kind == "skip") {
					visit(d)
				}
			}
		} else if isParserRuleKind(p.Selected.Kind) {
			for _, d := range p.AllDeclarations {
				if d.Active && d.Kind == "skip" {
					visit(d)
				}
			}
		}
	}

	type matcherTask struct {
		matcher Matcher
		decl    *f.Declaration
		literal string
	}
	var tasks []matcherTask
	tokenIdx := 0
	skipIdx := 0
	for _, d := range p.AllDeclarations {
		if !visited[d.ID] {
			continue
		}
		if d.Kind == "token" {
			m := Matcher{
				Index:    len(tasks),
				Kind:     MatcherToken,
				Internal: fmt.Sprintf("$token%d", tokenIdx),
				Public:   d.FlatName,
				Skip:     false,
				File:     d.File,
				Span:     d.Span,
			}
			tasks = append(tasks, matcherTask{matcher: m, decl: d})
			tokenIdx++
		} else if d.Kind == "skip" {
			m := Matcher{
				Index:    len(tasks),
				Kind:     MatcherSkip,
				Internal: fmt.Sprintf("$skip%d", skipIdx),
				Public:   "",
				Skip:     true,
				File:     d.File,
				Span:     d.Span,
			}
			tasks = append(tasks, matcherTask{matcher: m, decl: d})
			skipIdx++
		}
	}

	for i, lit := range literals {
		name := fmt.Sprintf("$literal%d", i)
		m := Matcher{
			Index:    len(tasks),
			Kind:     MatcherLiteral,
			Internal: name,
			Public:   name,
			Skip:     false,
			File:     lit.file,
			Span:     lit.span,
		}
		tasks = append(tasks, matcherTask{matcher: m, literal: lit.text})
	}

	matchers := make([]Matcher, len(tasks))
	for i, t := range tasks {
		matchers[i] = t.matcher
	}

	nb := &nfaBuilder{
		decls:        declsByID,
		classCache:   make(map[f.Identity]runeSet),
		expanding:    make(map[f.Identity]bool),
		cycleChecked: make(map[f.Identity]bool),
		maxStates:    cfg.MaxNFAStates,
	}
	rootStart, err := nb.newState(-1, "", "", tree.Span{})
	if err != nil {
		return nil, err
	}

	for _, task := range tasks {
		var frag nfaFrag
		if task.decl != nil {
			nb.expanding[task.decl.ID] = true
			frag, err = nb.compileExpr(task.decl, task.decl.Expression)
			delete(nb.expanding, task.decl.ID)
			if err != nil {
				return nil, err
			}
		} else {
			frag, err = nb.compileLiteral(task.literal, task.matcher.File, task.matcher.Internal, task.matcher.Span)
			if err != nil {
				return nil, err
			}
		}
		if nb.isNullable(frag) {
			declName := task.matcher.Public
			if declName == "" && task.decl != nil {
				declName = task.decl.FlatName
			}
			if declName == "" {
				declName = task.matcher.Internal
			}
			return nil, &CompileError{
				Kind:        CompileNullable,
				File:        task.matcher.File,
				Declaration: declName,
				Span:        task.matcher.Span,
				Message:     fmt.Sprintf("nullable %s matcher cannot match empty input", task.matcher.Kind),
			}
		}
		nb.states[frag.end].accept = int32(task.matcher.Index)
		nb.states[rootStart].eps = append(nb.states[rootStart].eps, frag.start)
	}

	return determinize(nb.states, rootStart, matchers, cfg)
}

func isParserRuleKind(kind string) bool {
	return kind == "node" || kind == "anyof" || kind == "root" || kind == "expr"
}

type nfaEdge struct {
	lo, hi byte
	to     int32
}

type nfaState struct {
	eps    []int32
	edges  []nfaEdge
	accept int32
}

type nfaFrag struct {
	start, end int32
}

type nfaBuilder struct {
	decls        map[f.Identity]*f.Declaration
	classCache   map[f.Identity]runeSet
	expanding    map[f.Identity]bool
	cycleChecked map[f.Identity]bool
	states       []nfaState
	maxStates    int
}

func (b *nfaBuilder) isNullable(frag nfaFrag) bool {
	if frag.start == frag.end {
		return true
	}
	visited := make(map[int32]bool)
	stack := []int32{frag.start}
	visited[frag.start] = true
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, next := range b.states[s].eps {
			if next == frag.end {
				return true
			}
			if !visited[next] {
				visited[next] = true
				stack = append(stack, next)
			}
		}
	}
	return false
}

func (b *nfaBuilder) compileClassRef(dep *f.Declaration, refFile, refDecl string, refSpan tree.Span) (runeSet, error) {
	if cached, ok := b.classCache[dep.ID]; ok {
		return cached, nil
	}
	if b.expanding[dep.ID] {
		return nil, &CompileError{
			Kind:        CompileCycle,
			File:        refFile,
			Declaration: refDecl,
			Span:        refSpan,
			Message:     fmt.Sprintf("cyclic %s reference to %s", dep.Kind, dep.FlatName),
		}
	}
	b.expanding[dep.ID] = true
	defer delete(b.expanding, dep.ID)
	rs, err := b.compileClass(dep, dep.Expression)
	if err != nil {
		return nil, err
	}
	b.classCache[dep.ID] = rs
	return rs, nil
}

func (b *nfaBuilder) newState(accept int32, file, decl string, span tree.Span) (int32, error) {
	if len(b.states) >= b.maxStates {
		return -1, &LimitError{
			Kind:        LimitNFAStates,
			Limit:       b.maxStates,
			Actual:      len(b.states) + 1,
			File:        file,
			Declaration: decl,
			Span:        span,
		}
	}
	id := int32(len(b.states))
	b.states = append(b.states, nfaState{accept: accept})
	return id, nil
}

func (b *nfaBuilder) compileClass(d *f.Declaration, e *f.Expr) (runeSet, error) {
	switch e.Kind {
	case f.ReferenceExpr:
		id := e.Reference.Identity
		if cached, ok := b.classCache[id]; ok {
			return cached, nil
		}
		dep, ok := b.decls[id]
		if !ok {
			return nil, fmt.Errorf("scannerdfa: unresolved class reference %s", id)
		}
		return b.compileClassRef(dep, d.File, d.FlatName, e.Span)
	case f.Literal, f.Scalar:
		return runeSetFromString(e.Text), nil
	case f.Range:
		lo, _ := utf8.DecodeRuneInString(e.Children[0].Text)
		hi, _ := utf8.DecodeRuneInString(e.Children[1].Text)
		return runeSetFromRange(lo, hi), nil
	case f.UnicodeClass:
		tbl, ok := f.UnicodeTable(e.Text)
		if !ok {
			return nil, fmt.Errorf("scannerdfa: unknown Unicode class %q", e.Text)
		}
		return runeSetFromUnicodeTable(tbl), nil
	case f.Complement:
		inner, err := b.compileClass(d, e.Children[0])
		if err != nil {
			return nil, err
		}
		return complementRuneSet(inner), nil
	case f.Fold:
		inner, err := b.compileClass(d, e.Children[0])
		if err != nil {
			return nil, err
		}
		return foldRuneSet(inner), nil
	case f.ASCIIFold:
		inner, err := b.compileClass(d, e.Children[0])
		if err != nil {
			return nil, err
		}
		return asciiFoldRuneSet(inner), nil
	case f.Choice:
		sets := make([]runeSet, 0, len(e.Children))
		for _, c := range e.Children {
			rs, err := b.compileClass(d, c)
			if err != nil {
				return nil, err
			}
			sets = append(sets, rs)
		}
		return unionRuneSets(sets...), nil
	default:
		return b.compileClass(d, e.Children[0])
	}
}

func (b *nfaBuilder) compileEmpty(file, decl string, span tree.Span) (nfaFrag, error) {
	s, err := b.newState(-1, file, decl, span)
	if err != nil {
		return nfaFrag{}, err
	}
	return nfaFrag{start: s, end: s}, nil
}

func (b *nfaBuilder) compileLiteral(text, file, decl string, span tree.Span) (nfaFrag, error) {
	if text == "" {
		return b.compileEmpty(file, decl, span)
	}
	start, err := b.newState(-1, file, decl, span)
	if err != nil {
		return nfaFrag{}, err
	}
	cur := start
	for i := 0; i < len(text); i++ {
		next, err := b.newState(-1, file, decl, span)
		if err != nil {
			return nfaFrag{}, err
		}
		b.states[cur].edges = append(b.states[cur].edges, nfaEdge{lo: text[i], hi: text[i], to: next})
		cur = next
	}
	return nfaFrag{start: start, end: cur}, nil
}

func (b *nfaBuilder) compileRuneSet(rs runeSet, file, decl string, span tree.Span) (nfaFrag, error) {
	start, err := b.newState(-1, file, decl, span)
	if err != nil {
		return nfaFrag{}, err
	}
	end, err := b.newState(-1, file, decl, span)
	if err != nil {
		return nfaFrag{}, err
	}
	seqs := utf8Sequences(rs)
	if len(seqs) == 0 {
		// Unmatchable empty class: start has no transitions to end.
		return nfaFrag{start: start, end: end}, nil
	}

	// Build a prefix trie over byte-range sequences to keep NFA state count compact.
	type trieKey struct {
		state int32
		lo    byte
		hi    byte
	}
	trie := make(map[trieKey]int32)
	for _, seq := range seqs {
		cur := start
		for i, br := range seq {
			if i == len(seq)-1 {
				b.states[cur].edges = append(b.states[cur].edges, nfaEdge{lo: br.lo, hi: br.hi, to: end})
				continue
			}
			k := trieKey{state: cur, lo: br.lo, hi: br.hi}
			next, ok := trie[k]
			if !ok {
				next, err = b.newState(-1, file, decl, span)
				if err != nil {
					return nfaFrag{}, err
				}
				b.states[cur].edges = append(b.states[cur].edges, nfaEdge{lo: br.lo, hi: br.hi, to: next})
				trie[k] = next
			}
			cur = next
		}
	}
	return nfaFrag{start: start, end: end}, nil
}

func (b *nfaBuilder) validateExprCycles(d *f.Declaration, e *f.Expr) error {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case f.ReferenceExpr:
		dep, ok := b.decls[e.Reference.Identity]
		if !ok {
			return fmt.Errorf("scannerdfa: unresolved reference %s", e.Reference.Identity)
		}
		if dep.Kind == "class" {
			_, err := b.compileClassRef(dep, d.File, d.FlatName, e.Span)
			return err
		}
		if b.cycleChecked[dep.ID] {
			return nil
		}
		if b.expanding[dep.ID] {
			return &CompileError{
				Kind:        CompileCycle,
				File:        d.File,
				Declaration: d.FlatName,
				Span:        e.Span,
				Message:     fmt.Sprintf("cyclic %s reference to %s", dep.Kind, dep.FlatName),
			}
		}
		b.expanding[dep.ID] = true
		err := b.validateExprCycles(dep, dep.Expression)
		delete(b.expanding, dep.ID)
		if err != nil {
			return err
		}
		b.cycleChecked[dep.ID] = true
		return nil
	case f.InlineClass:
		_, err := b.compileClass(d, e.Children[0])
		return err
	default:
		for _, c := range e.Children {
			if err := b.validateExprCycles(d, c); err != nil {
				return err
			}
		}
		return nil
	}
}

func (b *nfaBuilder) compileExpr(d *f.Declaration, e *f.Expr) (nfaFrag, error) {
	file := d.File
	declName := d.FlatName
	span := e.Span
	switch e.Kind {
	case f.Exact:
		n, err := strconv.Atoi(e.Count)
		if err != nil || n < 0 {
			return nfaFrag{}, fmt.Errorf("scannerdfa: invalid exact count %q", e.Count)
		}
		if n == 0 {
			if err := b.validateExprCycles(d, e.Children[0]); err != nil {
				return nfaFrag{}, err
			}
			return b.compileEmpty(file, declName, span)
		}
		first, err := b.compileExpr(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		cur := first
		for i := 1; i < n; i++ {
			next, err := b.compileExpr(d, e.Children[0])
			if err != nil {
				return nfaFrag{}, err
			}
			b.states[cur.end].eps = append(b.states[cur.end].eps, next.start)
			cur.end = next.end
		}
		return cur, nil
	case f.ReferenceExpr:
		dep, ok := b.decls[e.Reference.Identity]
		if !ok {
			return nfaFrag{}, fmt.Errorf("scannerdfa: unresolved reference %s", e.Reference.Identity)
		}
		if dep.Kind == "class" {
			rs, err := b.compileClassRef(dep, file, declName, span)
			if err != nil {
				return nfaFrag{}, err
			}
			return b.compileRuneSet(rs, file, declName, span)
		}
		if b.expanding[dep.ID] {
			return nfaFrag{}, &CompileError{
				Kind:        CompileCycle,
				File:        file,
				Declaration: declName,
				Span:        span,
				Message:     fmt.Sprintf("cyclic %s reference to %s", dep.Kind, dep.FlatName),
			}
		}
		b.expanding[dep.ID] = true
		defer delete(b.expanding, dep.ID)
		return b.compileExpr(dep, dep.Expression)
	case f.InlineClass:
		rs, err := b.compileClass(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		return b.compileRuneSet(rs, file, declName, span)
	case f.Literal:
		return b.compileLiteral(e.Text, file, declName, span)
	case f.Fold:
		if e.Children[0].Kind == f.Literal {
			text := e.Children[0].Text
			if text == "" {
				return b.compileEmpty(file, declName, span)
			}
			var cur nfaFrag
			first := true
			for _, r := range text {
				rs := foldRuneSet(runeSetFromSingle(r))
				part, err := b.compileRuneSet(rs, file, declName, span)
				if err != nil {
					return nfaFrag{}, err
				}
				if first {
					cur = part
					first = false
				} else {
					b.states[cur.end].eps = append(b.states[cur.end].eps, part.start)
					cur.end = part.end
				}
			}
			return cur, nil
		}
		rs, err := b.compileClass(d, e)
		if err != nil {
			return nfaFrag{}, err
		}
		return b.compileRuneSet(rs, file, declName, span)
	case f.ASCIIFold:
		if e.Children[0].Kind == f.Literal {
			text := e.Children[0].Text
			if text == "" {
				return b.compileEmpty(file, declName, span)
			}
			var cur nfaFrag
			first := true
			for _, r := range text {
				rs := asciiFoldRuneSet(runeSetFromSingle(r))
				part, err := b.compileRuneSet(rs, file, declName, span)
				if err != nil {
					return nfaFrag{}, err
				}
				if first {
					cur = part
					first = false
				} else {
					b.states[cur.end].eps = append(b.states[cur.end].eps, part.start)
					cur.end = part.end
				}
			}
			return cur, nil
		}
		rs, err := b.compileClass(d, e)
		if err != nil {
			return nfaFrag{}, err
		}
		return b.compileRuneSet(rs, file, declName, span)
	case f.Sequence:
		if len(e.Children) == 0 {
			return b.compileEmpty(file, declName, span)
		}
		cur, err := b.compileExpr(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		for _, c := range e.Children[1:] {
			next, err := b.compileExpr(d, c)
			if err != nil {
				return nfaFrag{}, err
			}
			b.states[cur.end].eps = append(b.states[cur.end].eps, next.start)
			cur.end = next.end
		}
		return cur, nil
	case f.Choice:
		if len(e.Children) == 1 {
			return b.compileExpr(d, e.Children[0])
		}
		start, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		end, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		for _, c := range e.Children {
			part, err := b.compileExpr(d, c)
			if err != nil {
				return nfaFrag{}, err
			}
			b.states[start].eps = append(b.states[start].eps, part.start)
			b.states[part.end].eps = append(b.states[part.end].eps, end)
		}
		return nfaFrag{start: start, end: end}, nil
	case f.Optional:
		part, err := b.compileExpr(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		start, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		end, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		b.states[start].eps = append(b.states[start].eps, part.start, end)
		b.states[part.end].eps = append(b.states[part.end].eps, end)
		return nfaFrag{start: start, end: end}, nil
	case f.ZeroOrMore:
		part, err := b.compileExpr(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		start, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		end, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		b.states[start].eps = append(b.states[start].eps, part.start, end)
		b.states[part.end].eps = append(b.states[part.end].eps, part.start, end)
		return nfaFrag{start: start, end: end}, nil
	case f.OneOrMore:
		part, err := b.compileExpr(d, e.Children[0])
		if err != nil {
			return nfaFrag{}, err
		}
		start, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		end, err := b.newState(-1, file, declName, span)
		if err != nil {
			return nfaFrag{}, err
		}
		b.states[start].eps = append(b.states[start].eps, part.start)
		b.states[part.end].eps = append(b.states[part.end].eps, part.start, end)
		return nfaFrag{start: start, end: end}, nil
	default:
		return b.compileExpr(d, e.Children[0])
	}
}

func computeByteClasses(states []nfaState) ([256]uint8, []byte) {
	var splits [256]bool
	splits[0] = true
	for _, st := range states {
		for _, edge := range st.edges {
			splits[edge.lo] = true
			if edge.hi < 255 {
				splits[edge.hi+1] = true
			}
		}
	}
	var byteClasses [256]uint8
	var reps []byte
	cls := uint8(0)
	for b := 0; b < 256; b++ {
		if splits[b] {
			cls = uint8(len(reps))
			reps = append(reps, byte(b))
		}
		byteClasses[b] = cls
	}
	return byteClasses, reps
}

func determinize(nfa []nfaState, rootStart int32, matchers []Matcher, opts Options) (*Table, error) {
	byteClasses, classReps := computeByteClasses(nfa)
	classCount := len(classReps)

	// Reusable scratch for epsilon closure.
	seen := make([]uint32, len(nfa))
	var gen uint32
	var stack []int32

	epsClosure := func(seeds []int32) ([]int32, int32) {
		gen++
		stack = stack[:0]
		var out []int32
		bestAccept := int32(-1)
		for _, s := range seeds {
			if seen[s] != gen {
				seen[s] = gen
				stack = append(stack, s)
			}
		}
		for len(stack) > 0 {
			s := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			out = append(out, s)
			if acc := nfa[s].accept; acc >= 0 && (bestAccept < 0 || acc < bestAccept) {
				bestAccept = acc
			}
			for _, next := range nfa[s].eps {
				if seen[next] != gen {
					seen[next] = gen
					stack = append(stack, next)
				}
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out, bestAccept
	}

	subsetKey := func(subset []int32) string {
		buf := make([]byte, len(subset)*4)
		for i, s := range subset {
			binary.LittleEndian.PutUint32(buf[i*4:], uint32(s))
		}
		return string(buf)
	}

	limitAttribution := func(bestAccept int32) (file, decl string, span tree.Span) {
		if bestAccept >= 0 && int(bestAccept) < len(matchers) {
			m := matchers[bestAccept]
			name := m.Public
			if name == "" {
				name = m.Internal
			}
			return m.File, name, m.Span
		}
		if len(matchers) > 0 {
			m := matchers[0]
			name := m.Public
			if name == "" {
				name = m.Internal
			}
			return m.File, name, m.Span
		}
		return "", "", tree.Span{}
	}

	checkLimits := func(numStates int, bestAccept int32) error {
		if numStates > opts.MaxDFAStates {
			file, decl, span := limitAttribution(bestAccept)
			return &LimitError{
				Kind:        LimitDFAStates,
				Limit:       opts.MaxDFAStates,
				Actual:      numStates,
				File:        file,
				Declaration: decl,
				Span:        span,
			}
		}
		transitions := numStates * classCount
		if transitions > opts.MaxTransitions {
			file, decl, span := limitAttribution(bestAccept)
			return &LimitError{
				Kind:        LimitTransitions,
				Limit:       opts.MaxTransitions,
				Actual:      transitions,
				File:        file,
				Declaration: decl,
				Span:        span,
			}
		}
		tableBytes := 256 + transitions*4 + numStates*4
		if tableBytes > opts.MaxTableBytes {
			file, decl, span := limitAttribution(bestAccept)
			return &LimitError{
				Kind:        LimitTableBytes,
				Limit:       opts.MaxTableBytes,
				Actual:      tableBytes,
				File:        file,
				Declaration: decl,
				Span:        span,
			}
		}
		return nil
	}

	// State 0 is DeadState; State 1 is StartState.
	startSubset, startAccept := epsClosure([]int32{rootStart})
	if err := checkLimits(2, startAccept); err != nil {
		return nil, err
	}

	stateByKey := make(map[string]int32)
	stateByKey[subsetKey(startSubset)] = StartState

	subsets := [][]int32{nil, startSubset}
	accept := []int32{-1, startAccept}
	transitions := make([]int32, 2*classCount)

	var moveBuf []int32
	for dfaID := int32(1); int(dfaID) < len(subsets); dfaID++ {
		curSubset := subsets[dfaID]
		rowOffset := int(dfaID) * classCount
		for c, b := range classReps {
			moveBuf = moveBuf[:0]
			for _, nfaID := range curSubset {
				for _, edge := range nfa[nfaID].edges {
					if b >= edge.lo && b <= edge.hi {
						moveBuf = append(moveBuf, edge.to)
					}
				}
			}
			if len(moveBuf) == 0 {
				transitions[rowOffset+c] = DeadState
				continue
			}
			nextSubset, nextAccept := epsClosure(moveBuf)
			key := subsetKey(nextSubset)
			nextID, ok := stateByKey[key]
			if !ok {
				nextID = int32(len(subsets))
				if err := checkLimits(int(nextID)+1, nextAccept); err != nil {
					return nil, err
				}
				stateByKey[key] = nextID
				subsets = append(subsets, nextSubset)
				accept = append(accept, nextAccept)
				transitions = append(transitions, make([]int32, classCount)...)
			}
			transitions[rowOffset+c] = nextID
		}
	}

	return &Table{
		Matchers:    matchers,
		ByteClasses: byteClasses,
		ClassCount:  classCount,
		NumStates:   len(subsets),
		Transitions: transitions,
		Accept:      accept,
	}, nil
}
