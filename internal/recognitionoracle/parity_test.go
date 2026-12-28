package recognitionoracle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	f "github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

const corpusDir = "../../gogen/testdata/recognition"

func (cfg *settings) UnmarshalJSON(data []byte) error {
	type portableSettings settings
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*portableSettings)(cfg)); err != nil {
		return unsupported("settings: %v", err)
	}
	return nil
}

type fixture struct {
	ID    string `json:"id"`
	Input string `json:"input"`
	Steps int    `json:"steps,omitempty"`
}

type observation struct {
	Status string `json:"status"`
	Tree   *tree  `json:"tree,omitempty"`
}

func recognized(parsed *tree) observation {
	if parsed == nil {
		return observation{Status: "reject"}
	}
	return observation{Status: "accept", Tree: parsed}
}

func oracleObservation(parsed *tree, err error) observation {
	switch {
	case errors.Is(err, errFuel):
		return observation{Status: "fuel-exhausted"}
	case errors.Is(err, errUnsupported):
		return observation{Status: "unsupported"}
	case err != nil:
		panic(err)
	default:
		return recognized(parsed)
	}
}

type comparison struct {
	Grammar  string
	Settings settings
	Fixture  fixture
	Fuel     int
}

var errInconclusive = errors.New("inconclusive parity: rerun with adequate budget")

func (c comparison) compare(want, got observation) error {
	var reason error
	switch {
	case exhausted(want.Status) || exhausted(got.Status):
		reason = errInconclusive
	case want.Status == "unsupported" || got.Status == "unsupported":
		reason = errUnsupported
	case want.Status != got.Status:
		reason = fmt.Errorf("outcome differs")
	case want.Status == "reject":
		return nil
	case !sameTree(want.Tree, got.Tree):
		reason = fmt.Errorf("root or capture slices differ")
	default:
		return nil
	}
	cfg, _ := json.Marshal(c.Settings)
	expected, _ := json.Marshal(want)
	actual, _ := json.Marshal(got)
	return fmt.Errorf("%s: %w\ngrammar:\n%s\ninput: %q\nsettings: %s, oracle fuel=%d, runtime steps=%d\nwant %s\ngot  %s",
		c.Fixture.ID, reason, c.Grammar, c.Fixture.Input, cfg, c.Fuel, c.Fixture.Steps, expected, actual)
}

func sameTree(left, right *tree) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.slice == right.slice && maps.EqualFunc(left.Fields, right.Fields, slices.Equal[[]slice])
}

func exhausted(status string) bool {
	return status == "fuel-exhausted" || status == "runtime-limit"
}

type suite struct {
	id         string
	path       string
	projected  string
	standalone bool
	cfg        settings
	cases      []fixture
	expected   map[string]observation
}

func TestReferenceParity(t *testing.T) {
	suites := readCorpus(t)
	suites = append(suites, handAuthoredSuites()...)
	suites = append(suites, enumerationSuites()...)
	runParity(t, suites)
}

func first(entry string) settings {
	budget := 1
	return settings{Entry: entry, ChoicePolicy: "first", Lookahead: &budget}
}

func longest(entry string) settings {
	return settings{Entry: entry, ChoicePolicy: "longest"}
}

func handAuthoredSuites() []suite {
	leaf := func(kind, text string, start, end int) slice {
		return slice{Kind: kind, Text: text, Bytes: [2]int{start, end}}
	}
	accept := func(kind, text string, fields map[string][]slice) observation {
		return recognized(&tree{slice: leaf(kind, text, 0, len(text)), Fields: fields})
	}
	reject := recognized(nil)
	nested := strings.Repeat("a", 1_000)
	return []suite{
		{
			id: "sequence", path: "testdata/subset.prosa", cfg: first("Sequence"),
			cases: []fixture{
				{ID: "ascii-word-and-literal", Input: "az+4"},
				{ID: "malformed-byte", Input: "az+#"},
				{ID: "wrong-ascii-class", Input: "az+z"},
				{ID: "trailing-token", Input: "az+42"},
				{ID: "word-is-not-a-digit", Input: "4+4"},
				{ID: "wrong-literal", Input: "az!4"},
			},
			expected: map[string]observation{
				"ascii-word-and-literal": accept("Sequence", "az+4", map[string][]slice{
					"name": {leaf("Word", "az", 0, 2)}, "digit": {leaf("DigitToken", "4", 3, 4)},
				}),
				"malformed-byte": reject, "wrong-ascii-class": reject, "trailing-token": reject,
				"word-is-not-a-digit": reject, "wrong-literal": reject,
			},
		},
		{
			id: "exact", path: "testdata/subset.prosa", cfg: first("Exact"),
			cases: []fixture{
				{ID: "captures-in-source-order", Input: "42!"},
				{ID: "too-few-iterations", Input: "4!"},
				{ID: "too-many-iterations", Input: "427!"},
			},
			expected: map[string]observation{
				"captures-in-source-order": accept("Exact", "42!", map[string][]slice{
					"digits": {leaf("DigitToken", "4", 0, 1), leaf("DigitToken", "2", 1, 2)},
				}),
				"too-few-iterations": reject, "too-many-iterations": reject,
			},
		},
		{
			id: "optional", path: "testdata/subset.prosa", cfg: first("Optional"),
			cases: []fixture{
				{ID: "absent-optional", Input: "(!"},
				{ID: "present-optional", Input: "()!"},
				{ID: "duplicate-optional", Input: "())!"},
			},
			expected: map[string]observation{
				"absent-optional": accept("Optional", "(!", nil), "present-optional": accept("Optional", "()!", nil),
				"duplicate-optional": reject,
			},
		},
		{
			id: "optional-sequence", path: "testdata/subset.prosa", cfg: first("OptionalSequence"),
			cases: []fixture{
				{ID: "optional-sequence-is-absent", Input: "!"},
				{ID: "optional-sequence-consumes-both", Input: "()!"},
				{ID: "partial-optional-sequence-rejects", Input: "(!"},
			},
			expected: map[string]observation{
				"optional-sequence-is-absent":       accept("OptionalSequence", "!", nil),
				"optional-sequence-consumes-both":   accept("OptionalSequence", "()!", nil),
				"partial-optional-sequence-rejects": reject,
			},
		},
		{
			id: "factored", path: "testdata/subset.prosa", cfg: first("Factored"),
			cases: []fixture{
				{ID: "factored-first-retries-before-commit", Input: "color()"},
				{ID: "factored-malformed", Input: "color("},
			},
			expected: map[string]observation{
				"factored-first-retries-before-commit": accept("Factored", "color()", map[string][]slice{
					"name": {leaf("Word", "color", 0, 5)},
				}),
				"factored-malformed": reject,
			},
		},
		{
			id: "equal-exits", path: "testdata/subset.prosa", cfg: longest("Tie"),
			cases: []fixture{{ID: "earlier-arm-wins", Input: "a"}, {ID: "both-arms-reject", Input: "4"}},
			expected: map[string]observation{
				"earlier-arm-wins": accept("Tie", "a", map[string][]slice{"earlier": {leaf("Word", "a", 0, 1)}}),
				"both-arms-reject": reject,
			},
		},
		{
			id: "lexical-overlap", path: "testdata/subset.prosa", cfg: first("Overlap"),
			cases: []fixture{
				{ID: "longer-literal-wins", Input: "==az"},
				{ID: "short-literal-reaches-second-arm", Input: "=az"},
				{ID: "longer-literal-still-needs-word", Input: "==4"},
			},
			expected: map[string]observation{
				"longer-literal-wins": accept("Overlap", "==az", map[string][]slice{"name": {leaf("Word", "az", 2, 4)}}),
				"short-literal-reaches-second-arm": accept("Overlap", "=az", map[string][]slice{
					"name": {leaf("Word", "az", 1, 3)},
				}),
				"longer-literal-still-needs-word": reject,
			},
		},
		{
			id: "lexical-endpoints", path: "testdata/lexical.prosa", cfg: first("Entry"),
			cases: []fixture{
				{ID: "completed-short-arm-wins-registration-tie", Input: "ab!"},
				{ID: "completed-long-arm-wins-registration-tie", Input: "abb!"},
				{ID: "later-word-wins-farther-end", Input: "abba!"},
			},
			expected: map[string]observation{
				"completed-short-arm-wins-registration-tie": accept("Entry", "ab!", map[string][]slice{
					"part": {leaf("Compound", "ab", 0, 2)},
				}),
				"completed-long-arm-wins-registration-tie": accept("Entry", "abb!", map[string][]slice{
					"part": {leaf("Compound", "abb", 0, 3)},
				}),
				"later-word-wins-farther-end": accept("Entry", "abba!", map[string][]slice{
					"word": {leaf("Word", "abba", 0, 4)},
				}),
			},
		},
		{
			id: "rootless-registration", path: "testdata/lexical.prosa", cfg: first("RootlessSequence"),
			cases: []fixture{
				{ID: "unused-longer-named-token-is-absent", Input: "ab"},
			},
			expected: map[string]observation{
				"unused-longer-named-token-is-absent": accept("RootlessSequence", "ab", map[string][]slice{}),
			},
		},
		{
			id: "rootless-implied-capture", path: "testdata/lexical.prosa", cfg: first("RootlessCapture"),
			cases: []fixture{
				{ID: "unused-named-token-does-not-shadow-literal", Input: "a"},
			},
			expected: map[string]observation{
				"unused-named-token-does-not-shadow-literal": accept("RootlessCapture", "a", map[string][]slice{
					"item": {leaf("$literal0", "a", 0, 1)},
				}),
			},
		},
		{
			id: "rootless-named-capture", path: "testdata/lexical.prosa", cfg: first("RootlessNamed"),
			cases: []fixture{
				{ID: "registered-named-token-wins-literal-tie", Input: "a"},
			},
			expected: map[string]observation{
				"registered-named-token-wins-literal-tie": accept("RootlessNamed", "a", map[string][]slice{
					"item": {leaf("Active", "a", 0, 1)},
				}),
			},
		},
		{
			id: "language-root-registration", path: "testdata/scanner-root.prosa", standalone: true, cfg: first("Entry"),
			cases: []fixture{
				{ID: "longer-named-token-without-reference", Input: "ab"},
				{ID: "language-root-preserves-named-kind", Input: "ac"},
			},
			expected: map[string]observation{
				"longer-named-token-without-reference": reject,
				"language-root-preserves-named-kind": accept("Entry", "ac", map[string][]slice{
					"item": {leaf("Active", "a", 0, 1)},
				}),
			},
		},
		{
			id: "nested-lexical-bounds", path: "testdata/lexical.prosa", cfg: first("NestedEntry"),
			cases: []fixture{
				{ID: "lexical-product-at-bound", Input: nested},
				{ID: "lexical-product-one-byte-short", Input: nested[:len(nested)-1]},
			},
			expected: map[string]observation{
				"lexical-product-at-bound": accept("NestedEntry", nested, map[string][]slice{
					"part": {leaf("Nested", nested, 0, len(nested))},
				}),
				"lexical-product-one-byte-short": reject,
			},
		},
		{
			id: "lexical-bounds", path: "testdata/lexical.prosa", cfg: first("BoundedEntry"),
			cases: []fixture{
				{ID: "exact-without-optional", Input: "!42"},
				{ID: "exact-with-optional", Input: "!42?"},
				{ID: "lexical-count-too-few", Input: "!4?"},
				{ID: "lexical-count-too-many", Input: "!427"},
			},
			expected: map[string]observation{
				"exact-without-optional": accept("BoundedEntry", "!42", map[string][]slice{
					"part": {leaf("Bounded", "!42", 0, 3)},
				}),
				"exact-with-optional": accept("BoundedEntry", "!42?", map[string][]slice{
					"part": {leaf("Bounded", "!42?", 0, 4)},
				}),
				"lexical-count-too-few": reject, "lexical-count-too-many": reject,
			},
		},
		{
			id: "zero-count", path: "testdata/zero.prosa", cfg: first("Zero"),
			cases: []fixture{
				{ID: "zero-count-literal-still-registers", Input: "ab"},
				{ID: "zero-count-needs-no-operand", Input: "a:b"},
			},
			expected: map[string]observation{
				"zero-count-literal-still-registers": reject,
				"zero-count-needs-no-operand":        accept("Zero", "a:b", nil),
			},
		},
	}
}

func enumerationSuites() []suite {
	return []suite{
		enumerated("enumerate-sequence", first("Sequence"), "a+0!", 4),
		enumerated("enumerate-exact", first("Exact"), "04!", 4),
		enumerated("enumerate-factored-first", first("Factored"), "a=()", 4),
		enumerated("enumerate-factored-longest", longest("Factored"), "a=()", 4),
		enumerated("enumerate-suffix-first", first("ShortOrLong"), "a()", 4),
		enumerated("enumerate-suffix-longest", longest("ShortOrLong"), "a()", 4),
	}
}

func enumerated(id string, cfg settings, alphabet string, maxLen int) suite {
	result := suite{id: id, path: "testdata/subset.prosa", cfg: cfg}
	var add func(string)
	add = func(input string) {
		result.cases = append(result.cases, fixture{ID: fmt.Sprintf("bytes-%x", input), Input: input})
		if len(input) < maxLen {
			for i := range len(alphabet) {
				add(input + alphabet[i:i+1])
			}
		}
	}
	add("")
	return result
}

func readCorpus(t *testing.T) []suite {
	t.Helper()
	type corpusCase struct {
		fixture
		Outcome string  `json:"outcome"`
		Tokens  []slice `json:"tokens"`
		Tree    *tree   `json:"tree"`
	}
	var corpus struct {
		Version int `json:"version"`
		Suites  []struct {
			ID       string       `json:"id"`
			Grammar  string       `json:"grammar"`
			Settings settings     `json:"settings"`
			Cases    []corpusCase `json:"cases"`
		} `json:"suites"`
	}
	type eligibility struct {
		ID      string `json:"id"`
		Include string `json:"include"`
		Exclude string `json:"exclude"`
	}
	var manifest struct {
		Version int           `json:"version"`
		Cases   []eligibility `json:"cases"`
	}
	readJSON(t, filepath.Join(corpusDir, "corpus.json"), &corpus)
	readJSON(t, "testdata/eligibility.json", &manifest)
	if corpus.Version != 1 || manifest.Version != 1 {
		t.Fatal("expected corpus and eligibility schema version 1")
	}
	index := make(map[string]eligibility)
	for _, item := range manifest.Cases {
		if _, duplicate := index[item.ID]; duplicate || item.ID == "" || (item.Include == "") == (item.Exclude == "") {
			t.Fatalf("eligibility must give each case one inclusion profile or exclusion reason: %+v", item)
		}
		index[item.ID] = item
	}
	required := map[string]bool{
		"committed-assignment-rejects-call":       false,
		"call-discards-failed-assignment-capture": false,
		"malformed-eof":                     false,
		"short-choice-leaves-shared-suffix": false,
		"long-choice-strands-shared-suffix": false,
	}
	var suites []suite
	for _, item := range corpus.Suites {
		s := suite{id: item.ID, path: filepath.Join(corpusDir, item.Grammar), cfg: item.Settings, expected: make(map[string]observation)}
		var profile string
		for _, c := range item.Cases {
			elig, ok := index[c.ID]
			if !ok {
				t.Fatalf("missing or duplicate corpus fixture %q in eligibility check", c.ID)
			}
			delete(index, c.ID)
			if elig.Exclude != "" {
				if _, mustRun := required[c.ID]; mustRun {
					t.Fatalf("required corpus fixture %q excluded: %s", c.ID, elig.Exclude)
				}
				continue
			}
			if profile != "" && profile != elig.Include {
				t.Fatalf("suite %s: oracle grammar projection must be consistent", item.ID)
			}
			profile = elig.Include
			switch profile {
			case "direct":
			case "without-space-skip":
				if item.Grammar != "choices.prosa" || !ascii(c.Input) || strings.Contains(c.Input, " ") || !coversInput(c.Input, c.Tokens) {
					t.Fatalf("fixture %s: space skip projection requires a choices.prosa case with fully tokenized, space-free ASCII input", c.ID)
				}
			default:
				t.Fatalf("fixture %s: unsupported inclusion profile %q", c.ID, profile)
			}
			s.cases = append(s.cases, c.fixture)
			prev := recognized(c.Tree)
			if prev.Status != c.Outcome {
				t.Fatalf("fixture %s: inconsistent hand-authored outcome %s", c.ID, c.Outcome)
			}
			s.expected[c.ID] = prev
			if _, ok := required[c.ID]; ok {
				required[c.ID] = true
			}
		}
		if len(s.cases) > 0 {
			if profile == "without-space-skip" {
				s.projected = withoutSpaceSkip(t, readFile(t, s.path))
			}
			suites = append(suites, s)
		}
	}
	for id := range index {
		t.Errorf("eligibility refers to missing corpus fixture %q", id)
	}
	for id, included := range required {
		if !included {
			t.Errorf("missing required corpus fixture %q", id)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	return suites
}

func coversInput(input string, tokens []slice) bool {
	pos := 0
	for _, token := range tokens {
		start, end := token.Bytes[0], token.Bytes[1]
		if start != pos || end <= start || end > len(input) || token.Text != input[start:end] {
			return false
		}
		pos = end
	}
	return pos == len(input)
}

func withoutSpaceSkip(t *testing.T, grammar string) string {
	t.Helper()
	const skip = "skip Space = \" \"+\n"
	if strings.Count(grammar, "\n"+skip) != 1 {
		t.Fatal("expected exactly one space skip declaration to project")
	}
	return strings.Replace(grammar, "\n"+skip, "\n", 1)
}

func runParity(t *testing.T, suites []suite) {
	t.Helper()
	dir := generatedWorkspace(t)
	refs := make(map[string]*oracle)
	for _, s := range suites {
		if _, duplicate := refs[s.id]; duplicate {
			t.Fatalf("duplicate parity suite %q", s.id)
		}
		selected := s.cfg.Entry
		if s.standalone {
			selected = ""
		}
		prog := compileGrammar(t, s.path, selected, nil)
		path := s.path
		if s.projected != "" {
			path = filepath.Join(t.TempDir(), "projected.prosa")
			writeFile(t, path, []byte(s.projected))
		}
		oracleProg := prog
		if path != s.path {
			oracleProg = compileGrammar(t, path, selected, nil)
		}
		var err error
		refs[s.id], err = prepare(oracleProg, s.cfg)
		if err != nil {
			t.Fatalf("%s: %v", s.id, err)
		}
		installGenerated(t, dir, s, prog)
	}
	runGenerated(t, dir)
	for _, s := range suites {
		t.Run(s.id, func(t *testing.T) {
			got := readObservations(t, dir, s)
			grammar := readFile(t, s.path)
			for _, c := range s.cases {
				check := comparison{Grammar: grammar, Fixture: c, Settings: s.cfg, Fuel: defaultFuel}
				parsed, err := refs[s.id].evaluate(c.Input, defaultFuel)
				ref := oracleObservation(parsed, err)
				if s.expected != nil {
					expected, ok := s.expected[c.ID]
					if !ok {
						t.Fatalf("fixture %s has no hand-authored expectation", c.ID)
					}
					if err := check.compare(expected, ref); err != nil {
						t.Errorf("expectation vs oracle: %v", err)
					}
					if err := check.compare(expected, got[c.ID]); err != nil {
						t.Errorf("expectation vs generated Go: %v", err)
					}
				}
				if err := check.compare(ref, got[c.ID]); err != nil {
					t.Errorf("oracle vs generated Go: %v", err)
				}
			}
		})
	}
}

func compileGrammar(t *testing.T, path, selected string, external map[string]string) *f.Program {
	t.Helper()
	prog, err := f.Compile(path, f.Options{Selected: selected, External: external})
	if err != nil {
		t.Fatal(err)
	}
	return prog
}

func generatedWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	goMod := strings.Replace(readFile(t, "../../go.mod"), "module github.com/xiam/prosa", "module fixture", 1)
	writeFile(t, filepath.Join(dir, "go.mod"), []byte(goMod))
	writeFile(t, filepath.Join(dir, "go.sum"), []byte(readFile(t, "../../go.sum")))
	return dir
}

func installGenerated(t *testing.T, dir string, s suite, prog *f.Program) {
	t.Helper()
	if s.id == "" || filepath.Base(s.id) != s.id || s.id == "." || s.id == ".." {
		t.Fatalf("invalid parity suite ID %q", s.id)
	}
	options := gogen.Options{Package: "generated"}
	if s.cfg.ChoicePolicy == "longest" {
		options.ChoicePolicy = "longest"
	}
	code, err := gogen.Generate(prog, options)
	if err != nil {
		t.Fatalf("%s: %v", s.id, err)
	}
	pkg := filepath.Join(dir, s.id)
	writeFile(t, filepath.Join(pkg, "parser.go"), code)
	writeFile(t, filepath.Join(pkg, "reader_test.go"), []byte(readFile(t, "testdata/reader_test.go.txt")))
	data, err := json.Marshal(s.cases)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pkg, "fixtures.json"), data)
}

func runGenerated(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("go", "test", "-mod=readonly", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated parser observations: %v\n%s", err, out)
	}
}

func readObservations(t *testing.T, dir string, s suite) map[string]observation {
	t.Helper()
	got := make(map[string]observation)
	readJSON(t, filepath.Join(dir, s.id, "observations.json"), &got)
	if len(got) != len(s.cases) {
		t.Fatalf("%s: got %d observations for %d inputs", s.id, len(got), len(s.cases))
	}
	for _, c := range s.cases {
		if _, ok := got[c.ID]; !ok {
			t.Fatalf("%s: no generated observation for %s", s.id, c.ID)
		}
	}
	return got
}

func readJSON(t *testing.T, path string, dest any) {
	t.Helper()
	if err := json.Unmarshal([]byte(readFile(t, path)), dest); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
