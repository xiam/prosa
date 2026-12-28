package lemonimport

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const nullablePrefixGrammar = `input ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID.
cols ::= prefix STAR.
`

func TestNullableRecursivePrefix(t *testing.T) {
	const direct = `node input = cols
node cols = (ID | STAR) (COMMA (ID | STAR))*
`
	const directLemon = `input ::= cols.
cols ::= ID.
cols ::= STAR.
cols ::= cols COMMA ID.
cols ::= cols COMMA STAR.
`
	const wrapped = `input ::= bracket.
bracket ::= BEGIN bracket END.
bracket ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID.
cols ::= prefix STAR.
`
	const wrappedDirect = `node input = bracket
node bracket = {
	BEGIN bracket END
	| cols
}
node cols = (ID | STAR) (COMMA (ID | STAR))*
`
	const mixed = `input ::= BEGIN cols END.
other ::= OPEN cols CLOSE.
prefix ::= cols COMMA.
prefix ::= .
cols ::= prefix item.
cols ::= prefix STAR.
item ::= ID.
item ::= ID SUFFIX.
`
	for _, policy := range []string{"longest", "first"} {
		t.Run(policy, func(t *testing.T) {
			res := convertPrefixRepeatably(t, nullablePrefixGrammar, ConvertOptions{ChoicePolicy: policy}, "cols")
			harness := nullablePrefixHarness("input") + archivedPrefixChecks
			t.Run("prefix", func(t *testing.T) {
				runGeneratedGoTest(t, "prefixlist", res.Prosa, "input", res.Report.ExternalTokens, policy, harness)
			})
			t.Run("empty-item-helper", func(t *testing.T) {
				src := strings.Replace(nullablePrefixGrammar, "prefix ID.", "prefix marker ID.", 1) + "marker ::= .\n"
				res := convertPrefixRepeatably(t, src, ConvertOptions{ChoicePolicy: policy}, "cols")
				runGeneratedGoTest(t, "prefixlist", res.Prosa, "input", res.Report.ExternalTokens, policy, harness)
			})
			t.Run("list-root", func(t *testing.T) {
				opts := ConvertOptions{Roots: []string{"cols"}, ChoicePolicy: policy}
				res := convertPrefixRepeatably(t, nullablePrefixGrammar, opts, "cols")
				harness := nullablePrefixHarness("cols") + archivedPrefixChecks
				runGeneratedGoTest(t, "prefixlist", res.Prosa, "cols", res.Report.ExternalTokens, policy, harness)
			})
			t.Run("direct", func(t *testing.T) {
				runGeneratedGoTest(t, "prefixlist", direct, "input", []string{"COMMA", "ID", "STAR"}, policy, harness)
			})
			if policy == "longest" {
				t.Run("direct-lemon", func(t *testing.T) {
					// Generic direct-list import currently requires longest.
					res := convertPrefixRepeatably(t, directLemon, ConvertOptions{ChoicePolicy: policy}, "cols")
					runGeneratedGoTest(t, "prefixlist", res.Prosa, "input", res.Report.ExternalTokens, policy, harness)
				})
			}
			t.Run("recursive-caller", func(t *testing.T) {
				res := convertPrefixRepeatably(t, wrapped, ConvertOptions{ChoicePolicy: policy}, "cols")
				harness := nullablePrefixHarness("input") + wrappedPrefixChecks
				t.Run("prefix", func(t *testing.T) {
					runGeneratedGoTest(t, "prefixlist", res.Prosa, "input", res.Report.ExternalTokens, policy, harness)
				})
				t.Run("direct", func(t *testing.T) {
					runGeneratedGoTest(t, "prefixlist", wrappedDirect, "input", res.Report.ExternalTokens, policy, harness)
				})
			})
			t.Run("mixed", func(t *testing.T) {
				for _, roots := range [][]string{{"input", "other"}, {"other", "input"}} {
					opts := ConvertOptions{Roots: roots, ChoicePolicy: policy}
					res := convertPrefixRepeatably(t, mixed, opts, "cols")
					open, close := "BEGIN", "END"
					if roots[0] == "other" {
						open, close = "OPEN", "CLOSE"
					}
					harness := nullablePrefixHarness(roots[0]) + fmt.Sprintf(mixedPrefixChecks, open, close)
					runGeneratedGoTest(t, "prefixlist", res.Prosa, roots[0], res.Report.ExternalTokens, policy, harness)
				}
			})
		})
	}
}

func convertPrefixRepeatably(t *testing.T, src string, opts ConvertOptions, lists ...string) ConvertResult {
	t.Helper()
	g, err := ParseWithOptions(src, ParseOptions{Filename: "prefix.y"})
	if err != nil {
		t.Fatal(err)
	}
	var first ConvertResult
	var bindings []byte
	for i := 0; i < 3; i++ {
		res, err := Convert(g, opts)
		if err != nil {
			t.Fatalf("Convert: %v", err)
		}
		if !res.Report.Compilable || !slices.Equal(res.Report.DesugaredLists, lists) {
			t.Fatalf("want lowered lists %v, report = %+v", lists, res.Report)
		}
		if strings.Contains(res.Prosa, "node prefix =") {
			t.Fatal("unexpected prefix node in lowered fragment")
		}
		b, err := GenerateTokenBindings(res.Report.ExternalTokens, opts.ChoicePolicy)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first, bindings = res, b
		} else if res.Prosa != first.Prosa || !bytes.Equal(b, bindings) {
			t.Fatal("fragment or token bindings changed on repeat conversion")
		}
	}
	return first
}

func TestNullableRecursivePrefixRefusals(t *testing.T) {
	const blockedEntry = `%left EMPTY.
%left ID.
input ::= cols.
input ::= ID END.
prefix ::= . [EMPTY]
prefix ::= cols COMMA.
cols ::= prefix ID.
`
	nonassoc := strings.NewReplacer("%left EMPTY.\n%left ID.", "%nonassoc ID.", "[EMPTY]", "[ID]").Replace(blockedEntry)
	const blockedItem = `%left LOW.
%left COMMA.
input ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID. [LOW]
cols ::= prefix ID COMMA EXTRA.
`
	const callerSeparator = `%right COMMA.
input ::= outer pad COMMA END.
outer ::= cols. [COMMA]
pad ::= .
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID.
`
	const zeroWidthCycle = `input ::= cols.
prefix ::= .
prefix ::= cols.
cols ::= prefix ID.
`
	const nullableItem = `input ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix item.
item ::= .
`
	const cyclicItem = `input ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix item.
item ::= OPEN nested CLOSE.
item ::= ID.
nested ::= item.
`
	const unprovedCallerEntry = `input ::= bracket.
bracket ::= BEGIN bracket END.
bracket ::= pad cols.
pad ::= .
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID.
cols ::= prefix STAR.
`
	const fallbackSeparator = `%fallback COMMA ALIAS.
input ::= cols.
prefix ::= .
prefix ::= cols COMMA.
cols ::= prefix ID.
`
	for _, tc := range []struct {
		name, src string
		roots     []string
		want      string
	}{
		{"blocked-entry", blockedEntry, []string{"input", "cols"}, "empty-prefix entry for cols under root input on ID"},
		{"blocked-entry-reversed", blockedEntry, []string{"cols", "input"}, "empty-prefix entry for cols under root input on ID"},
		{"explicit-error", nonassoc, nil, "Lemon selects explicit error on ID"},
		{"blocked-item-reduction", blockedItem, nil, "item of cols under root input on COMMA"},
		{"competing-caller", callerSeparator, nil, "caller outer of list cols under root input"},
		{"independent-prefix-use", nullablePrefixGrammar + "other ::= prefix END.\n", []string{"input", "other"}, "also used in other"},
		{"independent-prefix-root", nullablePrefixGrammar, []string{"input", "prefix"}, "cannot also be a selected root"},
		{"non-consuming-loop", zeroWidthCycle, nil, "conflict"},
		{"nullable-item", nullableItem, nil, "nullable item in list cols"},
		{"cyclic-item", cyclicItem, nil, "cyclic item item"},
		{"unproved-caller-entry", unprovedCallerEntry, nil, "nullable child conflict entering bracket inside recursive rule bracket"},
		{"separator-fallback", fallbackSeparator, nil, "separator for cols under root input on ALIAS"},
	} {
		for _, policy := range []string{"longest", "first"} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				_, err := parseAndConvert(tc.src, ConvertOptions{Roots: tc.roots, ChoicePolicy: policy})
				var located *SourceError
				if !errors.As(err, &located) || located.Pos.Line < 1 || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("wanted source diagnostic containing %q, got %v", tc.want, err)
				}
			})
		}
	}
}

func nullablePrefixHarness(root string) string {
	return prefixTreeHarness(root, "cols")
}

func prefixTreeHarness(root, target string) string {
	return fmt.Sprintf(`package prefixlist

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
)

type node struct {
	env tree.Envelope
	tokens []p.Token
	children []*node
}
func (n *node) Info() tree.Envelope { return n.env }
func (n *node) Child(i int) (tree.Node, bool) {
	if i >= len(n.children) { return nil, false }
	return n.children[i], true
}

type input []p.Token
func (input) Begin() (tree.SourceID, p.Mark) { return "prefix", p.Mark{} }
func (input) DiscardBefore(int) {}
func (s input) Read(m p.Mark, _ p.Request) (p.Read, error) {
	if m.Byte >= len(s)*2 {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: len(s)*2}}, nil
	}
	tok := s[m.Byte/2]
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: m.Byte + 2}}, nil
}

func parse(t *testing.T, words string) (*node, error) {
	t.Helper()
	var toks input
	for i, kind := range strings.Fields(words) {
		toks = append(toks, p.Token{Kind: p.TokenKind(kind), Text: kind, Span: tree.Span{Source: "prefix", Start: 2*i, End: 2*i+2}})
	}
	rules := map[string]p.Rule{"entry": Prosa%s()}
	if err := ProsaRegisterRules(rules); err != nil { t.Fatal(err) }
	builders := p.Builders[*node]{
		Node: func(b p.Build[*node]) (*node, error) {
			n := &node{env: tree.NewEnvelope(b.Kind, b.Span)}
			for _, f := range b.Fields { n.children = append(n.children, f.Nodes...) }
			for i := 0; i < b.Tokens.Len(); i++ {
				tk, _ := b.Tokens.At(i)
				n.tokens = append(n.tokens, tk)
			}
			return n, nil
		},
		File: func(sp tree.Span, ch []*node, _ []p.Trivia) (*node, error) {
			return &node{env: tree.NewEnvelope("$file", sp), children: ch}, nil
		},
		Error: func(_ string, prob p.Problem) (*node, error) { return nil, fmt.Errorf("parse: %%v", prob) },
	}
	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders, p.Limits{})
	if err != nil { t.Fatal(err) }
	file, _, err := engine.Start(toks, "").Run()
	if err != nil { return nil, err }
	if file.env.Span.Start != 0 || file.env.Span.End != len(toks)*2 || len(file.children) != 1 {
		t.Fatalf("incomplete parse for %%q: %%+v", words, file)
	}
	n := file.children[0]
	for n.env.Kind != %q {
		if len(n.children) != 1 {
			t.Fatalf("expected a single path to target for %%q, got %%d children of %%s", words, len(n.children), n.env.Kind)
		}
		n = n.children[0]
	}
	return n, nil
}

func checkTokens(t *testing.T, n *node, words string, start int) {
	t.Helper()
	want := strings.Fields(words)
	var got []string
	for i, tk := range n.tokens {
		got = append(got, string(tk.Kind))
		if tk.Span != (tree.Span{Source: "prefix", Start: start+2*i, End: start+2*i+2}) {
			t.Fatalf("token %%q has span %%+v", tk.Kind, tk.Span)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got tokens %%v, want %%v", got, want)
	}
}

func checkSpan(t *testing.T, n *node, start, end int) {
	t.Helper()
	if want := (tree.Span{Source: "prefix", Start: start, End: end}); n.env.Span != want {
		t.Fatalf("got %%s span %%+v, want %%+v", n.env.Kind, n.env.Span, want)
	}
}
`, root, target)
}

const archivedPrefixChecks = `
func listTokens(n *node) []p.Token {
	out := append([]p.Token(nil), n.tokens...)
	for _, child := range n.children { out = append(out, listTokens(child)...) }
	return out
}

func TestRecognitionAndSpans(t *testing.T) {
	for _, words := range []string{"ID", "STAR COMMA ID", "ID COMMA STAR", "STAR COMMA STAR COMMA ID"} {
		n, err := parse(t, words)
		if err != nil { t.Fatalf("rejected %q: %v", words, err) }
		checkSpan(t, n, 0, 2*len(strings.Fields(words)))
		checkTokens(t, &node{tokens: listTokens(n)}, words, 0)
		for _, child := range n.children {
			if child.env.Kind == "prefix" { t.Fatalf("unexpected prefix child in %q", words) }
		}
	}
	for _, words := range []string{"", "ID COMMA", "COMMA ID", "ID STAR", "ID COMMA COMMA STAR", "STAR COMMA ID ID"} {
		if _, err := parse(t, words); err == nil { t.Fatalf("accepted %q", words) }
	}
}
`

const wrappedPrefixChecks = `
func TestRecursiveCaller(t *testing.T) {
	for _, tc := range []struct {
		input, list string
		start int
	}{
		{"ID", "ID", 0},
		{"BEGIN ID END", "ID", 2},
		{"BEGIN ID COMMA STAR END", "ID COMMA STAR", 2},
		{"BEGIN BEGIN STAR COMMA ID END END", "STAR COMMA ID", 4},
	} {
		n, err := parse(t, tc.input)
		if err != nil { t.Fatalf("rejected %q: %v", tc.input, err) }
		checkSpan(t, n, tc.start, tc.start+2*len(strings.Fields(tc.list)))
		checkTokens(t, n, tc.list, tc.start)
	}
	for _, words := range []string{"BEGIN END", "BEGIN COMMA ID END", "BEGIN ID COMMA END", "BEGIN ID", "ID END"} {
		if _, err := parse(t, words); err == nil { t.Fatalf("accepted %q", words) }
	}
}
`

const mixedPrefixChecks = `
func TestMixedItems(t *testing.T) {
	open, close := %q, %q
	words := "ID SUFFIX COMMA STAR COMMA ID"
	n, err := parse(t, open+" "+words+" "+close)
	if err != nil { t.Fatal(err) }
	checkSpan(t, n, 2, 14)
	checkTokens(t, n, "COMMA STAR COMMA", 6)
	if len(n.children) != 2 { t.Fatalf("want two item children, got %%+v", n.children) }
	for i, expected := range []struct{ words string; start int }{{"ID SUFFIX", 2}, {"ID", 12}} {
		item := n.children[i]
		if item.env.Kind != "item" { t.Fatalf("want item, got %%q", item.env.Kind) }
		checkTokens(t, item, expected.words, expected.start)
		checkSpan(t, item, expected.start, expected.start+2*len(strings.Fields(expected.words)))
	}
	for _, words := range []string{open+" "+close, open+" ID COMMA "+close, open+" ID STAR "+close, open+" ID COMMA STAR", open+" COMMA ID "+close} {
		if _, err := parse(t, words); err == nil { t.Fatalf("accepted %%q", words) }
	}
}
`
