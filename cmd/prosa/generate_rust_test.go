package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileAndRunGeneratedRust(t *testing.T, generatedPath string, testMod string) {
	t.Helper()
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

	generated, err := os.ReadFile(generatedPath)
	if err != nil {
		t.Fatalf("read generated rust: %v", err)
	}

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "cli_rust_test.rs")
	binPath := filepath.Join(tmpDir, "cli_rust_test_bin")

	combined := string(generated) + "\n" + testMod
	if err := os.WriteFile(srcPath, []byte(combined), 0o600); err != nil {
		t.Fatalf("write rust test source: %v", err)
	}

	compileCmd := exec.Command(rustc, "--edition", "2021", "--test", "-D", "warnings", "-o", binPath, srcPath)
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("rustc failed: %v\n%s", err, string(out))
	}

	runCmd := exec.Command(binPath, "--nocapture")
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rust test binary failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "test result: ok.") {
		t.Fatalf("unexpected rust test output:\n%s", string(out))
	}
}

func TestGenerateRustStandaloneDeterministicAndCompiles(t *testing.T) {
	dir := t.TempDir()
	grammarPath := filepath.Join(dir, "assign.prosa")
	grammar := `language Assign
skip WS = (" " | "\t" | "\n")+
token Ident = [a-z]+
token Num = [0-9]+
root Entry = Ident->name "=" Num->value ";"
`
	if err := os.WriteFile(grammarPath, []byte(grammar), 0o600); err != nil {
		t.Fatalf("write grammar: %v", err)
	}

	out1 := filepath.Join(dir, "parser1.rs")
	out2 := filepath.Join(dir, "parser2.rs")

	if err := run([]string{
		"generate-rust",
		"-in", grammarPath,
		"-out", out1,
		"-mode", "standalone",
		"-choice-policy", "first",
		"-lookahead", "2",
		"-max-steps", "1000",
		"-max-depth", "64",
		"-max-input-bytes", "4096",
		"-max-token-bytes", "256",
	}); err != nil {
		t.Fatalf("first generate-rust failed: %v", err)
	}
	if err := run([]string{
		"generate-rust",
		"-in", grammarPath,
		"-out", out2,
		"-mode", "standalone",
		"-choice-policy", "first",
		"-lookahead", "2",
		"-max-steps", "1000",
		"-max-depth", "64",
		"-max-input-bytes", "4096",
		"-max-token-bytes", "256",
	}); err != nil {
		t.Fatalf("second generate-rust failed: %v", err)
	}

	b1, err := os.ReadFile(out1)
	if err != nil {
		t.Fatalf("read out1: %v", err)
	}
	b2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatalf("read out2: %v", err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("generate-rust output is not deterministic")
	}

	compileAndRunGeneratedRust(t, out1, `
#[cfg(test)]
mod cli_standalone_tests {
    use super::*;

    #[test]
    fn parses_assignment() {
        let node = parse_str("input.prosa", "  alpha = 42 ; ").expect("parse ok");
        assert_eq!(node.kind, "Entry");
        assert_eq!(node.fields.get("name").map(|v| v.len()), Some(1));
        assert_eq!(node.fields.get("value").map(|v| v.len()), Some(1));
    }
}
`)
}

func TestGenerateRustHostModeCompiles(t *testing.T) {
	dir := t.TempDir()
	grammarPath := filepath.Join(dir, "host.prosa")
	grammar := `language HostPair
token Word = [a-z]+
root Pair = Word->left ":" Word->right
`
	if err := os.WriteFile(grammarPath, []byte(grammar), 0o600); err != nil {
		t.Fatalf("write grammar: %v", err)
	}

	outPath := filepath.Join(dir, "host_parser.rs")
	if err := run([]string{
		"generate-rust",
		"-in", grammarPath,
		"-out", outPath,
		"-mode", "host",
		"-choice-policy", "longest",
	}); err != nil {
		t.Fatalf("generate-rust host mode failed: %v", err)
	}

	compileAndRunGeneratedRust(t, outPath, `
#[cfg(test)]
mod cli_host_tests {
    use super::*;

    struct VecReader {
        source: String,
        tokens: Vec<Token>,
    }

    impl TokenReader for VecReader {
        fn begin(&mut self) -> (SourceId, Mark) {
            (self.source.clone(), Mark::new(0))
        }

        fn read(&mut self, mark: Mark, _request: &ReadRequest) -> Result<Read, Diagnostic> {
            for tok in &self.tokens {
                if tok.span.end > mark.byte {
                    return Ok(Read::token(tok.clone(), Mark::new(tok.span.end)));
                }
            }
            let end = self.tokens.last().map(|t| t.span.end).unwrap_or(0);
            Ok(Read::eof(Mark::new(end)))
        }
    }

    #[test]
    fn parses_host_tokens() {
        let mut reader = VecReader {
            source: "host.txt".to_string(),
            tokens: vec![
                Token::new("Word", "key", Span::new("host.txt", 0, 3)),
                Token::new(":", ":", Span::new("host.txt", 3, 4)),
                Token::new("Word", "val", Span::new("host.txt", 4, 7)),
            ],
        };
        let node = parse_reader(&mut reader).expect("host parse ok");
        assert_eq!(node.kind, "Pair");
        assert_eq!(node.fields.get("left").map(|v| v.len()), Some(1));
        assert_eq!(node.fields.get("right").map(|v| v.len()), Some(1));
    }
}
`)
}

func TestGenerateRustRefusesInvalidInputsWithoutTouchingOutput(t *testing.T) {
	dir := t.TempDir()
	validGrammar := filepath.Join(dir, "valid.prosa")
	if err := os.WriteFile(validGrammar, []byte("language Valid\ntoken Word = [a-z]+\nroot Entry = Word\n"), 0o600); err != nil {
		t.Fatalf("write valid grammar: %v", err)
	}
	rootlessGrammar := filepath.Join(dir, "rootless.prosa")
	if err := os.WriteFile(rootlessGrammar, []byte("token Word = [a-z]+\nnode Item = Word\n"), 0o600); err != nil {
		t.Fatalf("write rootless grammar: %v", err)
	}

	outPath := filepath.Join(dir, "existing.rs")
	const sentinel = "// untouched sentinel\n"
	if err := os.WriteFile(outPath, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "missing-required-flags",
			args: []string{"generate-rust", "-in", validGrammar},
		},
		{
			name: "unsupported-mode",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-mode", "lexical-only"},
		},
		{
			name: "unsupported-choice-policy",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-choice-policy", "all"},
		},
		{
			name: "mutually-exclusive-select-and-entry-rule",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-select", "Entry", "-entry-rule", "Entry"},
		},
		{
			name: "negative-max-steps",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-max-steps", "-1"},
		},
		{
			name: "unknown-entry-rule",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-entry-rule", "DoesNotExist"},
		},
		{
			name: "rootless-without-select",
			args: []string{"generate-rust", "-in", rootlessGrammar, "-out", outPath},
		},
		{
			name: "unbounded-lookahead-with-longest",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-choice-policy", "longest", "-unbounded-lookahead"},
		},
		{
			name: "host-mode-max-input-bytes",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-mode", "host", "-max-input-bytes", "1"},
		},
		{
			name: "host-mode-max-token-bytes",
			args: []string{"generate-rust", "-in", validGrammar, "-out", outPath, "-mode", "host", "-max-token-bytes", "1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(tc.args); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			got, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read sentinel after %s: %v", tc.name, err)
			}
			if string(got) != sentinel {
				t.Fatalf("output file modified on error for %s: got %q", tc.name, string(got))
			}
		})
	}
}
