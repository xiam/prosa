package rustgen_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xiam/prosa/codegenir"
	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/rustgen"
)

const recognitionCorpusDir = "../gogen/testdata/recognition"

type corpusValue struct {
	Kind   string                   `json:"kind"`
	Bytes  []int                    `json:"bytes"`
	Text   string                   `json:"text"`
	Source string                   `json:"source,omitempty"`
	Fields map[string][]corpusValue `json:"fields,omitempty"`
}

type corpusCase struct {
	ID              string        `json:"id"`
	Input           string        `json:"input"`
	Outcome         string        `json:"outcome"`
	DiagnosticStage string        `json:"diagnosticStage"`
	Tokens          []corpusValue `json:"tokens,omitempty"`
	Tree            *corpusValue  `json:"tree,omitempty"`
}

type rustCaseResult struct {
	ID              string        `json:"id"`
	Outcome         string        `json:"outcome"`
	DiagnosticStage string        `json:"diagnosticStage"`
	ScanStage       string        `json:"scanStage"`
	LexFailed       bool          `json:"lexFailed"`
	ParseFailed     bool          `json:"parseFailed"`
	LexError        string        `json:"lexError,omitempty"`
	ParseError      string        `json:"parseError,omitempty"`
	Tokens          []corpusValue `json:"tokens,omitempty"`
	Tree            *corpusValue  `json:"tree,omitempty"`
}

func rustByteSliceLiteral(s string) string {
	var b strings.Builder
	b.WriteString("&[")
	for i := 0; i < len(s); i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d", s[i])
	}
	b.WriteString("]")
	return b.String()
}

func buildRustCorpusHarness(cases []corpusCase) string {
	var b strings.Builder
	b.WriteString(`
fn json_escape(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {
                out.push_str(&format!("\\u{:04x}", c as u32));
            }
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

fn token_to_json(tok: &Token) -> String {
    format!(
        "{{\"kind\":{},\"bytes\":[{},{}],\"text\":{},\"source\":{}}}",
        json_escape(&tok.kind),
        tok.span.start,
        tok.span.end,
        json_escape(&tok.text),
        json_escape(&tok.span.source),
    )
}

fn value_to_json(val: &Value, input: &str) -> String {
    match val {
        Value::Token(tok) => token_to_json(tok),
        Value::Node(node) => node_to_json(node, input),
    }
}

fn node_to_json(node: &Node, input: &str) -> String {
    let text = input.get(node.span.start..node.span.end).unwrap_or("");
    let mut fields_json = String::new();
    fields_json.push('{');
    let mut first_field = true;
    for (name, values) in &node.fields {
        if values.is_empty() {
            continue;
        }
        if !first_field {
            fields_json.push(',');
        }
        first_field = false;
        fields_json.push_str(&json_escape(name));
        fields_json.push_str(":[");
        for (idx, val) in values.iter().enumerate() {
            if idx > 0 {
                fields_json.push(',');
            }
            fields_json.push_str(&value_to_json(val, input));
        }
        fields_json.push(']');
    }
    fields_json.push('}');
    format!(
        "{{\"kind\":{},\"bytes\":[{},{}],\"text\":{},\"source\":{},\"fields\":{}}}",
        json_escape(&node.kind),
        node.span.start,
        node.span.end,
        json_escape(text),
        json_escape(&node.span.source),
        fields_json,
    )
}

fn collect_tokens(source: &str, input: &str) -> Result<Vec<Token>, (&'static str, String)> {
    let mut reader = DfaTokenReader::from_str(source, input);
    let (_src, mut mark) = reader.begin();
    let req = ReadRequest::default();
    let mut out = Vec::new();
    loop {
        match reader.read(mark, &req) {
            Ok(rd) => match rd.status {
                ReadStatus::TokenReady(tok) => {
                    out.push(tok);
                    mark = rd.next;
                }
                ReadStatus::EndOfInput => break,
            },
            Err(d) => {
                if let Some(lim) = reader.take_limit_error() {
                    return Err(("limit", lim.to_string()));
                }
                let st = match d.stage {
                    DiagnosticStage::Lex => "lex",
                    DiagnosticStage::Parse => "parse",
                };
                return Err((st, d.to_string()));
            }
        }
    }
    Ok(out)
}

fn main() {
    let cases: &[(&str, &[u8])] = &[
`)
	for _, c := range cases {
		fmt.Fprintf(&b, "        (%q, %s),\n", c.ID, rustByteSliceLiteral(c.Input))
	}
	b.WriteString(`    ];

    let mut out = String::new();
    out.push('[');
    for (idx, (id, raw)) in cases.iter().enumerate() {
        if idx > 0 {
            out.push(',');
        }
        let input = std::str::from_utf8(raw).expect("corpus case must be valid UTF-8");
        let lex_res = collect_tokens(id, input);
        let parse_res = parse_str(id, input);

        let (scan_stage, lex_failed, lex_err, tokens_json) = match &lex_res {
            Ok(toks) => {
                let mut arr = String::from("[");
                for (i, t) in toks.iter().enumerate() {
                    if i > 0 {
                        arr.push(',');
                    }
                    arr.push_str(&token_to_json(t));
                }
                arr.push(']');
                ("ok", false, String::new(), Some(arr))
            }
            Err((st, msg)) => (*st, true, msg.clone(), None),
        };

        let (parse_failed, parse_err, tree_json, outcome, stage) = match &parse_res {
            Ok(node) => (false, String::new(), Some(node_to_json(node, input)), "accept", "none"),
            Err(ParseError::Diagnostic(d)) => {
                let st = match d.stage {
                    DiagnosticStage::Lex => "lex",
                    DiagnosticStage::Parse => "parse",
                };
                (true, d.to_string(), None, "reject", st)
            }
            Err(ParseError::Limit(lim)) => (true, lim.to_string(), None, "reject", "limit"),
        };

        out.push_str(&format!(
            "{{\"id\":{},\"outcome\":{},\"diagnosticStage\":{},\"scanStage\":{},\"lexFailed\":{},\"parseFailed\":{}",
            json_escape(id),
            json_escape(outcome),
            json_escape(stage),
            json_escape(scan_stage),
            lex_failed,
            parse_failed,
        ));
        if !lex_err.is_empty() {
            out.push_str(&format!(",\"lexError\":{}", json_escape(&lex_err)));
        }
        if !parse_err.is_empty() {
            out.push_str(&format!(",\"parseError\":{}", json_escape(&parse_err)));
        }
        if let Some(toks) = tokens_json {
            out.push_str(&format!(",\"tokens\":{}", toks));
        }
        if let Some(tree) = tree_json {
            out.push_str(&format!(",\"tree\":{}", tree));
        }
        out.push('}');
    }
    out.push(']');
    println!("{}", out);
}
`)
	return b.String()
}

func runRustCorpusBinary(t *testing.T, generated []byte, cases []corpusCase) []rustCaseResult {
	t.Helper()
	rustc := findRustc(t)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "corpus_runner.rs")
	binPath := filepath.Join(tmpDir, "corpus_runner")

	var combined bytes.Buffer
	combined.Write(generated)
	combined.WriteString("\n")
	combined.WriteString(buildRustCorpusHarness(cases))

	if err := os.WriteFile(srcPath, combined.Bytes(), 0o600); err != nil {
		t.Fatalf("write rust corpus runner: %v", err)
	}

	compileCmd := exec.Command(rustc, "--edition", "2021", "-D", "warnings", "-o", binPath, srcPath)
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("rustc failed: %v\n%s", err, string(out))
	}

	runCmd := exec.Command(binPath)
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rust corpus runner failed: %v\n%s", err, string(out))
	}

	var results []rustCaseResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &results); err != nil {
		t.Fatalf("decode rust corpus output: %v\nraw:\n%s", err, string(out))
	}
	return results
}

func findRustc(t *testing.T) string {
	t.Helper()
	rustc := "/usr/bin/rustc"
	if _, err := os.Stat(rustc); err == nil {
		return rustc
	}
	found, err := exec.LookPath("rustc")
	if err != nil {
		if os.Getenv("PROSA_REQUIRE_RUSTC") != "" {
			t.Fatalf("rustc required (PROSA_REQUIRE_RUSTC set): %v", err)
		}
		t.Skipf("rustc not found: %v", err)
	}
	return found
}

func checkCorpusCase(want corpusCase, got rustCaseResult) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: %s", want.ID, fmt.Sprintf(format, args...))
	}
	if got.ID != want.ID {
		return fail("result ID = %q, want %q", got.ID, want.ID)
	}
	if got.LexFailed && !got.ParseFailed {
		return fail("parse_str accepted input that DfaTokenReader rejected")
	}
	if got.LexFailed && got.DiagnosticStage != "lex" {
		return fail("parse_str reported stage %s when DfaTokenReader failed lexing", got.DiagnosticStage)
	}
	if got.Outcome != want.Outcome || got.DiagnosticStage != want.DiagnosticStage {
		return fail("outcome/stage = %s/%s, want %s/%s (lexError: %q, parseError: %q)",
			got.Outcome, got.DiagnosticStage, want.Outcome, want.DiagnosticStage, got.LexError, got.ParseError)
	}
	if got.DiagnosticStage == "lex" {
		if want.Tokens != nil || want.Tree != nil {
			return fail("lex rejection must omit tokens and tree")
		}
		if got.ScanStage != "lex" {
			return fail("direct scan stage = %s, want lex (lexError: %q)", got.ScanStage, got.LexError)
		}
		if len(got.Tokens) != 0 {
			return fail("lex rejection must produce no tokens, got %d", len(got.Tokens))
		}
		return nil
	}
	if got.ScanStage != "ok" {
		return fail("direct scan stage = %s, want ok (lexError: %q)", got.ScanStage, got.LexError)
	}
	if want.Tokens == nil {
		return fail("lexical success requires tokens")
	}
	if len(got.Tokens) != len(want.Tokens) {
		return fail("token count = %d, want %d", len(got.Tokens), len(want.Tokens))
	}
	for i, tok := range got.Tokens {
		path := fmt.Sprintf("token[%d]", i)
		if err := checkCorpusValue(want.ID, want.Input, path, want.Tokens[i], tok); err != nil {
			return fail("%v", err)
		}
	}
	if got.DiagnosticStage == "parse" {
		if want.Tree != nil || got.Tree != nil {
			return fail("parse rejection must have no tree")
		}
		return nil
	}
	if want.Tree == nil || want.Tree.Fields == nil {
		return fail("acceptance requires a tree with fields")
	}
	if got.Tree == nil {
		return fail("acceptance missing tree")
	}
	if err := checkCorpusValue(want.ID, want.Input, "tree", *want.Tree, *got.Tree); err != nil {
		return fail("%v", err)
	}
	return nil
}

func checkCorpusValue(id, input, path string, want, got corpusValue) error {
	if want.Fields == nil {
		if got.Fields != nil {
			return fmt.Errorf("%s: expected a token, got a node", path)
		}
		return checkCorpusSlice(id, input, path, want, got)
	}
	if got.Fields == nil {
		return fmt.Errorf("%s: expected a node, got a token", path)
	}
	if err := checkCorpusSlice(id, input, path, want, got); err != nil {
		return err
	}
	wantNames := slices.Sorted(maps.Keys(want.Fields))
	gotNames := slices.Sorted(maps.Keys(got.Fields))
	if !slices.Equal(gotNames, wantNames) {
		return fmt.Errorf("%s: field names = %v, want %v", path, gotNames, wantNames)
	}
	for _, name := range wantNames {
		gotVals := got.Fields[name]
		wantVals := want.Fields[name]
		if len(gotVals) != len(wantVals) {
			return fmt.Errorf("%s.%s: value count = %d, want %d", path, name, len(gotVals), len(wantVals))
		}
		for i := range wantVals {
			childPath := fmt.Sprintf("%s.%s[%d]", path, name, i)
			if err := checkCorpusValue(id, input, childPath, wantVals[i], gotVals[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkCorpusSlice(id, input, path string, want, got corpusValue) error {
	if got.Kind != want.Kind {
		return fmt.Errorf("%s: kind = %q, want %q", path, got.Kind, want.Kind)
	}
	if got.Source != id {
		return fmt.Errorf("%s: source = %q, want %q", path, got.Source, id)
	}
	if !slices.Equal(got.Bytes, want.Bytes) {
		return fmt.Errorf("%s: byte span = %v, want %v", path, got.Bytes, want.Bytes)
	}
	if len(got.Bytes) != 2 || got.Bytes[0] < 0 || got.Bytes[1] < got.Bytes[0] || got.Bytes[1] > len(input) {
		return fmt.Errorf("%s: byte span %v outside input", path, got.Bytes)
	}
	if sliceText := input[got.Bytes[0]:got.Bytes[1]]; sliceText != want.Text {
		return fmt.Errorf("%s: source slice = %q, want %q", path, sliceText, want.Text)
	}
	if got.Text != want.Text {
		return fmt.Errorf("%s: text = %q, want %q", path, got.Text, want.Text)
	}
	return nil
}

func TestPortableRecognitionCorpus(t *testing.T) {
	var corpus struct {
		Version        int    `json:"version"`
		UnicodeVersion string `json:"unicodeVersion"`
		Suites         []struct {
			ID       string `json:"id"`
			Grammar  string `json:"grammar"`
			Settings struct {
				Entry        string `json:"entry"`
				ChoicePolicy string `json:"choicePolicy"`
				Lookahead    *int   `json:"lookahead"`
			} `json:"settings"`
			Cases []corpusCase `json:"cases"`
		} `json:"suites"`
	}

	data, err := os.ReadFile(filepath.Join(recognitionCorpusDir, "corpus.json"))
	if err != nil {
		t.Fatalf("read corpus.json: %v", err)
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("decode corpus.json: %v", err)
	}
	if corpus.Version != 1 || corpus.UnicodeVersion == "" || len(corpus.Suites) == 0 {
		t.Fatal("expected version 1, a Unicode version, and at least one suite")
	}

	seenSuites := map[string]bool{}
	for _, suite := range corpus.Suites {
		suite := suite
		t.Run(suite.ID, func(t *testing.T) {
			if suite.ID == "" || filepath.Base(suite.ID) != suite.ID || suite.ID == "." || suite.ID == ".." {
				t.Fatalf("invalid suite ID %q", suite.ID)
			}
			if seenSuites[suite.ID] {
				t.Fatalf("duplicate suite ID %q", suite.ID)
			}
			seenSuites[suite.ID] = true

			switch suite.Settings.ChoicePolicy {
			case "first":
				if suite.Settings.Lookahead == nil || *suite.Settings.Lookahead != 1 {
					t.Fatal("standalone first requires effective lookahead 1")
				}
			case "longest":
				if suite.Settings.Lookahead != nil {
					t.Fatal("longest requires null lookahead")
				}
			default:
				t.Fatalf("unsupported choice policy %q", suite.Settings.ChoicePolicy)
			}
			if suite.Settings.Entry == "" {
				t.Fatal("missing entry")
			}

			prog, err := fragments.Compile(filepath.Join(recognitionCorpusDir, suite.Grammar), fragments.Options{
				Selected: suite.Settings.Entry,
			})
			if err != nil {
				t.Fatalf("Compile(%s): %v", suite.Grammar, err)
			}
			src, err := rustgen.Generate(prog, rustgen.Options{
				ChoicePolicy: codegenir.ChoicePolicy(suite.Settings.ChoicePolicy),
			})
			if err != nil {
				t.Fatalf("rustgen.Generate: %v", err)
			}

			results := runRustCorpusBinary(t, src, suite.Cases)
			if len(results) != len(suite.Cases) {
				t.Fatalf("got %d results for %d cases", len(results), len(suite.Cases))
			}

			var controlIdx = -1
			for i, fixture := range suite.Cases {
				got := results[i]
				t.Run(fixture.ID, func(t *testing.T) {
					if err := checkCorpusCase(fixture, got); err != nil {
						t.Fatal(err)
					}
				})
				if controlIdx == -1 && len(fixture.Tokens) > 0 {
					controlIdx = i
				}
			}

			t.Run("negative-control/wrong-expected-span", func(t *testing.T) {
				if controlIdx == -1 {
					t.Fatal("negative control needs a fixture with significant tokens")
				}
				bad := suite.Cases[controlIdx]
				bad.Tokens = slices.Clone(bad.Tokens)
				bad.Tokens[0].Bytes = slices.Clone(bad.Tokens[0].Bytes)
				if len(bad.Tokens[0].Bytes) != 2 {
					t.Fatalf("%s: malformed negative control span", bad.ID)
				}
				bad.Tokens[0].Bytes[1]--
				err := checkCorpusCase(bad, results[controlIdx])
				want := bad.ID + ": token[0]: byte span"
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("wrong expected span: got %v, want diagnostic containing %q", err, want)
				}
			})

			t.Run("negative-control/limit-error-not-parse", func(t *testing.T) {
				if controlIdx == -1 {
					t.Fatal("negative control needs a fixture with significant tokens")
				}
				expectParseReject := suite.Cases[controlIdx]
				expectParseReject.Outcome = "reject"
				expectParseReject.DiagnosticStage = "parse"
				expectParseReject.Tree = nil
				limitResult := rustCaseResult{
					ID:              expectParseReject.ID,
					Outcome:         "reject",
					DiagnosticStage: "limit",
					ScanStage:       "ok",
					ParseFailed:     true,
					ParseError:      "limit exceeded",
					Tokens:          results[controlIdx].Tokens,
				}
				err := checkCorpusCase(expectParseReject, limitResult)
				want := expectParseReject.ID + ": outcome/stage = reject/limit, want reject/parse"
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("limit error vs parse reject: got %v, want diagnostic containing %q", err, want)
				}
			})

			for i, fixture := range suite.Cases {
				if fixture.DiagnosticStage != "lex" {
					continue
				}
				lexFixture := fixture
				lexResult := results[i]
				t.Run("negative-control/lex-reject-direct-scan-ok", func(t *testing.T) {
					bad := lexResult
					bad.ScanStage = "ok"
					bad.LexFailed = false
					bad.Tokens = nil
					err := checkCorpusCase(lexFixture, bad)
					want := lexFixture.ID + ": direct scan stage = ok, want lex"
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("direct scan ok on lex reject: got %v, want diagnostic containing %q", err, want)
					}
				})
				t.Run("negative-control/lex-reject-direct-scan-parse", func(t *testing.T) {
					bad := lexResult
					bad.ScanStage = "parse"
					bad.LexFailed = true
					bad.Tokens = nil
					err := checkCorpusCase(lexFixture, bad)
					want := lexFixture.ID + ": direct scan stage = parse, want lex"
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("direct scan parse on lex reject: got %v, want diagnostic containing %q", err, want)
					}
				})
				break
			}
		})
	}
}

func TestRustConformanceFocusedFeatures(t *testing.T) {
	t.Run("anyof-ambiguity-node", func(t *testing.T) {
		prog := loadProgram(t, `language AnyofCheck
skip WS = " "+
token WORD = [a-z]+

node branch_a = WORD->left
node branch_b = WORD->right
anyof choice = branch_a | branch_b
root item = choice
`)
		src, err := rustgen.Generate(prog, rustgen.Options{})
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		compileAndRunRust(t, src, `
#[cfg(test)]
mod anyof_conformance {
    use super::*;

    #[test]
    fn packs_ambiguous_alternatives() {
        let node = parse_str("anyof.prosa", "alpha").expect("anyof parse ok");
        assert_eq!(node.kind, "item");
        assert_eq!(node.span, Span::new("anyof.prosa", 0, 5));
        assert_eq!(node.children.len(), 1);
        let amb = &node.children[0];
        assert!(amb.is_ambiguity());
        assert_eq!(amb.kind, KIND_AMBIGUITY);
        assert_eq!(amb.children.len(), 2);
        assert_eq!(amb.children[0].kind, "choice");
        assert_eq!(amb.children[0].children[0].kind, "branch_a");
        assert_eq!(amb.children[1].kind, "choice");
        assert_eq!(amb.children[1].children[0].kind, "branch_b");
    }
}
`)
	})

	t.Run("host-token-reader-bindings", func(t *testing.T) {
		prog := loadProgram(t, `language HostCheck
token ID = [a-z]+
token NUM = [0-9]+

root binding = ID->name "=" NUM->value
`)
		src, err := rustgen.Generate(prog, rustgen.Options{
			Mode: codegenir.ModeHost,
		})
		if err != nil {
			t.Fatalf("Generate host mode: %v", err)
		}
		compileAndRunRust(t, src, `
#[cfg(test)]
mod host_conformance {
    use super::*;

    struct CustomReader {
        source: SourceId,
        tokens: Vec<Token>,
        end_byte: usize,
        requests: Vec<ReadRequest>,
    }

    impl TokenReader for CustomReader {
        fn begin(&mut self) -> (SourceId, Mark) {
            (self.source.clone(), Mark::new(0))
        }

        fn read(&mut self, mark: Mark, request: &ReadRequest) -> Result<Read, Diagnostic> {
            self.requests.push(request.clone());
            let idx = self.tokens.partition_point(|t| t.span.end <= mark.byte);
            if idx >= self.tokens.len() {
                return Ok(Read::eof(Mark::new(self.end_byte)));
            }
            let tok = self.tokens[idx].clone();
            let next = Mark::new(tok.span.end);
            Ok(Read::token(tok, next))
        }
    }

    #[test]
    fn binds_custom_token_reader() {
        let mut reader = CustomReader {
            source: "host://custom".to_string(),
            tokens: vec![
                Token::new("ID", "limit", Span::new("host://custom", 0, 5)),
                Token::new("$literal0", "=", Span::new("host://custom", 6, 7)),
                Token::new("NUM", "99", Span::new("host://custom", 8, 10)),
            ],
            end_byte: 10,
            requests: Vec::new(),
        };
        let node = parse_reader(&mut reader).expect("host parse ok");
        assert_eq!(node.kind, "binding");
        assert_eq!(node.span, Span::new("host://custom", 0, 10));
        assert_eq!(node.fields.get("name").map(|v| v.len()), Some(1));
        assert_eq!(node.fields.get("value").map(|v| v.len()), Some(1));
        assert!(!reader.requests.is_empty());
    }
}
`)
	})

	t.Run("expr-precedence-and-tails", func(t *testing.T) {
		prog := loadProgram(t, `language ExprCheck
skip WS = " "+
token NUM = [0-9]+

node arg = NUM
node call_tail = arg ")"

expr calc = {
  atom NUM;
  prefix 30 "-";
  infix left 10 "+";
  infix left 20 "*";
  infix right 15 "^";
  postfix 40 "(" tail call_tail;
}

root entry = calc->result
`)
		src, err := rustgen.Generate(prog, rustgen.Options{})
		if err != nil {
			t.Fatalf("Generate expr: %v", err)
		}
		compileAndRunRust(t, src, `
#[cfg(test)]
mod expr_conformance {
    use super::*;

    #[test]
    fn parses_prefix_postfix_and_precedence_tails() {
        let node = parse_str("expr.prosa", "-1 + 2 * 3(4) ^ 5 ^ 6").expect("expr parse ok");
        assert_eq!(node.kind, "entry");
        assert_eq!(node.span, Span::new("expr.prosa", 0, 21));
        let results = node.fields.get("result").expect("result field");
        assert_eq!(results.len(), 1);
        let add = match &results[0] {
            Value::Node(n) => n,
            Value::Token(_) => panic!("expected calc node in result field"),
        };
        // Top-level '+' (prec 10): (-1) + ((2 * 3(4)) ^ (5 ^ 6))
        assert_eq!(add.tokens[0].text, "+");
        assert_eq!(add.children.len(), 2);
        let neg = &add.children[0];
        assert_eq!(neg.tokens[0].text, "-");
        assert_eq!(neg.children.len(), 1);
        assert_eq!(neg.children[0].tokens[0].text, "1");

        // Right-associative '^' (prec 15): left is (2 * 3(4)), right is (5 ^ 6)
        let pow_outer = &add.children[1];
        assert_eq!(pow_outer.tokens[0].text, "^");
        assert_eq!(pow_outer.children.len(), 2);

        let mul = &pow_outer.children[0];
        assert_eq!(mul.tokens[0].text, "*");
        assert_eq!(mul.children.len(), 2);
        assert_eq!(mul.children[0].tokens[0].text, "2");
        let call = &mul.children[1];
        assert_eq!(call.tokens[0].text, "(");
        assert_eq!(call.children.len(), 2);
        assert_eq!(call.children[0].tokens[0].text, "3");
        assert_eq!(call.children[1].kind, "call_tail");

        let pow_inner = &pow_outer.children[1];
        assert_eq!(pow_inner.tokens[0].text, "^");
        assert_eq!(pow_inner.children.len(), 2);
        assert_eq!(pow_inner.children[0].tokens[0].text, "5");
        assert_eq!(pow_inner.children[1].tokens[0].text, "6");
    }
}
`)
	})

	t.Run("execution-budgets", func(t *testing.T) {
		prog := loadProgram(t, `language BudgetCheck
skip WS = " "+
token WORD = [a-z]+

root list = WORD+
`)
		src, err := rustgen.Generate(prog, rustgen.Options{
			Budgets: codegenir.Budgets{
				MaxInputBytes: 16,
				MaxTokenBytes: 8,
			},
		})
		if err != nil {
			t.Fatalf("Generate budgets: %v", err)
		}
		compileAndRunRust(t, src, `
#[cfg(test)]
mod budget_conformance {
    use super::*;

    #[test]
    fn enforces_input_token_and_step_budgets() {
        let err_input = parse_str("b.prosa", "a b c d e f g h i j").expect_err("input limit");
        match err_input {
            ParseError::Limit(lim) => assert_eq!(lim.stage, LimitStage::Input),
            other => panic!("expected input limit error, got {:?}", other),
        }

        let err_tok = parse_str("b.prosa", "abcdefghijk").expect_err("token limit");
        match err_tok {
            ParseError::Limit(lim) => assert_eq!(lim.stage, LimitStage::Scanner),
            other => panic!("expected scanner limit error, got {:?}", other),
        }

        let limits = Limits {
            max_steps: 1,
            ..Limits::default()
        };
        let err_steps = parse_str_with_limits("b.prosa", "a b c", limits).expect_err("step limit");
        match err_steps {
            ParseError::Limit(lim) => assert_eq!(lim.stage, LimitStage::Parser),
            other => panic!("expected parser limit error, got {:?}", other),
        }
    }
}
`)
	})
}
