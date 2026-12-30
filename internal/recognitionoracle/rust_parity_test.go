package recognitionoracle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/rustgen"
)

// TestReferenceParityRust verifies three-way parity between the reference
// evaluator, generated Go parsers, and generated Rust parsers on the common
// eligible oracle subset (internal/recognitionoracle/testdata/eligibility.json
// projections of gogen/testdata/recognition/corpus.json plus hand-authored
// reference suites).
//
// Reference-evaluator exclusions are documented in testdata/eligibility.json
// (Unicode property classes, non-ASCII matches, space skip in trailing-token
// rejection, and unbounded node repetition). Those cases are covered directly
// by rustgen.TestPortableRecognitionCorpus.
func TestReferenceParityRust(t *testing.T) {
	rustc := "/usr/bin/rustc"
	if _, err := os.Stat(rustc); err != nil {
		var lookErr error
		rustc, lookErr = exec.LookPath("rustc")
		if lookErr != nil {
			if os.Getenv("PROSA_REQUIRE_RUSTC") != "" {
				t.Fatalf("rustc required (PROSA_REQUIRE_RUSTC set): %v", lookErr)
			}
			t.Skipf("rustc not found: %v", lookErr)
		}
	}

	suites := readCorpus(t)
	suites = append(suites, handAuthoredSuites()...)

	goDir := generatedWorkspace(t)
	refs := make(map[string]*oracle)
	rustObs := make(map[string]map[string]observation)

	for _, s := range suites {
		if _, duplicate := refs[s.id]; duplicate {
			t.Fatalf("duplicate parity suite %q", s.id)
		}
		selected := s.cfg.Entry
		if s.standalone {
			selected = ""
		}
		prog := compileGrammar(t, s.path, selected, nil)
		oraclePath := s.path
		if s.projected != "" {
			oraclePath = filepath.Join(t.TempDir(), "projected.prosa")
			writeFile(t, oraclePath, []byte(s.projected))
		}
		oracleProg := prog
		if oraclePath != s.path {
			oracleProg = compileGrammar(t, oraclePath, selected, nil)
		}
		var err error
		refs[s.id], err = prepare(oracleProg, s.cfg)
		if err != nil {
			t.Fatalf("%s: %v", s.id, err)
		}
		installGenerated(t, goDir, s, prog)
		rustObs[s.id] = runRustParitySuite(t, rustc, s, prog)
	}

	runGenerated(t, goDir)

	for _, s := range suites {
		t.Run(s.id, func(t *testing.T) {
			goGot := readObservations(t, goDir, s)
			rustGot := rustObs[s.id]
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
					if err := check.compare(expected, goGot[c.ID]); err != nil {
						t.Errorf("expectation vs generated Go: %v", err)
					}
					if err := check.compare(expected, rustGot[c.ID]); err != nil {
						t.Errorf("expectation vs generated Rust: %v", err)
					}
				}
				if err := check.compare(ref, rustGot[c.ID]); err != nil {
					t.Errorf("oracle vs generated Rust: %v", err)
				}
				if err := check.compare(goGot[c.ID], rustGot[c.ID]); err != nil {
					t.Errorf("generated Go vs generated Rust: %v", err)
				}
			}
		})
	}
}

func runRustParitySuite(t *testing.T, rustc string, s suite, prog *f.Program) map[string]observation {
	t.Helper()
	opts := rustgen.Options{}
	if s.cfg.ChoicePolicy == "longest" {
		opts.ChoicePolicy = codegenir.ChoicePolicy("longest")
	}
	code, err := rustgen.Generate(prog, opts)
	if err != nil {
		t.Fatalf("%s: rustgen.Generate: %v", s.id, err)
	}

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "parity_runner.rs")
	binPath := filepath.Join(tmpDir, "parity_runner")

	var combined bytes.Buffer
	combined.Write(code)
	combined.WriteString("\n")
	combined.WriteString(buildRustParityHarness(s.cases))

	writeFile(t, srcPath, combined.Bytes())

	compileCmd := exec.Command(rustc, "--edition", "2021", "-D", "warnings", "-o", binPath, srcPath)
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: rustc failed: %v\n%s", s.id, err, string(out))
	}

	runCmd := exec.Command(binPath)
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: rust parity runner failed: %v\n%s", s.id, err, string(out))
	}

	got := make(map[string]observation)
	if err := json.Unmarshal(bytes.TrimSpace(out), &got); err != nil {
		t.Fatalf("%s: decode rust parity output: %v\nraw:\n%s", s.id, err, string(out))
	}
	if len(got) != len(s.cases) {
		t.Fatalf("%s: got %d rust observations for %d inputs", s.id, len(got), len(s.cases))
	}
	return got
}

func buildRustParityHarness(cases []fixture) string {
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

fn slice_to_json(kind: &str, text: &str, start: usize, end: usize) -> String {
    format!(
        "{{\"kind\":{},\"bytes\":[{},{}],\"text\":{}}}",
        json_escape(kind),
        start,
        end,
        json_escape(text),
    )
}

fn tree_to_json(node: &Node, input: &str) -> String {
    let text = input.get(node.span.start..node.span.end).unwrap_or("");
    let mut fields_json = String::from("{");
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
            match val {
                Value::Token(tok) => {
                    fields_json.push_str(&slice_to_json(&tok.kind, &tok.text, tok.span.start, tok.span.end));
                }
                Value::Node(child) => {
                    let ctext = input.get(child.span.start..child.span.end).unwrap_or("");
                    fields_json.push_str(&slice_to_json(&child.kind, ctext, child.span.start, child.span.end));
                }
            }
        }
        fields_json.push(']');
    }
    fields_json.push('}');
    format!(
        "{{\"kind\":{},\"bytes\":[{},{}],\"text\":{},\"fields\":{}}}",
        json_escape(&node.kind),
        node.span.start,
        node.span.end,
        json_escape(text),
        fields_json,
    )
}

fn main() {
    let cases: &[(&str, &[u8], usize)] = &[
`)
	for _, c := range cases {
		var byteLit strings.Builder
		byteLit.WriteString("&[")
		for i := 0; i < len(c.Input); i++ {
			if i > 0 {
				byteLit.WriteString(", ")
			}
			fmt.Fprintf(&byteLit, "%d", c.Input[i])
		}
		byteLit.WriteString("]")
		fmt.Fprintf(&b, "        (%q, %s, %d),\n", c.ID, byteLit.String(), c.Steps)
	}
	b.WriteString(`    ];

    let mut out = String::from("{");
    for (idx, (id, raw, steps)) in cases.iter().enumerate() {
        if idx > 0 {
            out.push(',');
        }
        let input = std::str::from_utf8(raw).expect("parity fixture must be valid UTF-8");
        let limits = Limits {
            max_steps: *steps,
            ..Limits::default()
        };
        let obs = match parse_str_with_limits(id, input, limits) {
            Ok(node) => format!("{{\"status\":\"accept\",\"tree\":{}}}", tree_to_json(&node, input)),
            Err(ParseError::Limit(_)) => "{\"status\":\"runtime-limit\"}".to_string(),
            Err(ParseError::Diagnostic(_)) => "{\"status\":\"reject\"}".to_string(),
        };
        out.push_str(&format!("{}:{}", json_escape(id), obs));
    }
    out.push('}');
    println!("{}", out);
}
`)
	return b.String()
}
