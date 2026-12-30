package rustgen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/rustgen"
)

const rustRuntimeTests = `
#[cfg(test)]
mod tests {
    use super::Token as Lexeme;
    use super::*;

    fn tok(kind: &str, text: &str, start: usize, end: usize) -> Lexeme {
        Lexeme::new(kind, text, Span::new("test.prosa", start, end))
    }

    fn tok_src(source: &str, kind: &str, text: &str, start: usize, end: usize) -> Lexeme {
        Lexeme::new(kind, text, Span::new(source, start, end))
    }

    struct HostReader {
        source: SourceId,
        tokens: Vec<Token>,
        input_len: usize,
        fail_at_byte: Option<usize>,
        discarded: Vec<usize>,
        seen_requests: Vec<(Mark, ReadRequest)>,
    }

    impl TokenReader for HostReader {
        fn begin(&mut self) -> (SourceId, Mark) {
            (self.source.clone(), Mark::new(0))
        }

        fn read(&mut self, mark: Mark, request: &ReadRequest) -> Result<Read, Diagnostic> {
            self.seen_requests.push((mark, request.clone()));
            if let Some(bad) = self.fail_at_byte {
                if mark.byte >= bad {
                    return Err(Diagnostic::lex(
                        Span::new(self.source.clone(), bad, bad + 1),
                        "invalid host byte",
                    ));
                }
            }
            let idx = self.tokens.partition_point(|t| t.span.end <= mark.byte);
            if idx >= self.tokens.len() {
                return Ok(Read::eof(Mark::new(self.input_len)));
            }
            let t = self.tokens[idx].clone();
            let next = Mark::new(t.span.end);
            Ok(Read::token(t, next))
        }

        fn discard_before(&mut self, byte_offset: usize) {
            self.discarded.push(byte_offset);
        }
    }

    #[test]
    fn host_token_reader_and_mark_save_restore() {
        let mut reader = HostReader {
            source: "host://unit.src".to_string(),
            tokens: vec![
                tok_src("host://unit.src", "IDENT", "alpha", 0, 5),
                tok_src("host://unit.src", "NUM", "42", 6, 8),
            ],
            input_len: 8,
            fail_at_byte: None,
            discarded: Vec::new(),
            seen_requests: Vec::new(),
        };
        let mut p = Parser::new(&mut reader, Limits::default());
        assert_eq!(p.source(), "host://unit.src");
        assert_eq!(p.mark(), Mark::new(0));

        let saved = p.save();
        let t1 = p.expect_kind("IDENT").expect("IDENT");
        assert_eq!(t1.text, "alpha");
        assert_eq!(t1.span.source, "host://unit.src");
        assert_eq!(p.mark(), Mark::new(5));

        p.restore(saved);
        assert_eq!(p.mark(), Mark::new(0));
        let t1_again = p.expect_kind("IDENT").expect("IDENT again");
        assert_eq!(t1_again.text, "alpha");
        let t2 = p.expect_kind("NUM").expect("NUM");
        assert_eq!(t2.text, "42");
        p.expect_eof().expect("eof");
        drop(p);
        assert_eq!(
            reader.seen_requests,
            vec![
                (Mark::new(0), ReadRequest::expected("IDENT")),
                (Mark::new(0), ReadRequest::expected("IDENT")),
                (Mark::new(5), ReadRequest::expected("NUM")),
                (Mark::new(8), ReadRequest::expected("end of input")),
            ]
        );
    }

    #[test]
    fn host_source_id_preserved_in_token_result_and_eof_diagnostic() {
        let src = "host://stream-42";
        let mut reader = HostReader {
            source: src.to_string(),
            tokens: vec![tok_src(src, "IDENT", "hello", 0, 5)],
            input_len: 5,
            fail_at_byte: None,
            discarded: Vec::new(),
            seen_requests: Vec::new(),
        };
        let mut p = Parser::new(&mut reader, Limits::default());
        let t = p.expect_kind("IDENT").expect("IDENT");
        assert_eq!(t.span, Span::new(src, 0, 5));

        let err = p.expect_kind("SEMI").expect_err("expected EOF diagnostic");
        match err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Parse);
                assert_eq!(d.span, Span::point(src, 5));
                assert_eq!(d.found, None);
            }
            other => panic!("expected parse diagnostic, got {:?}", other),
        }
    }

    #[test]
    fn negative_lookahead_reports_actual_token_and_isolates_speculative_expected() {
        // Case 1: next token A at bytes 2..3 after skipped trivia; !A must report
        // offending token A and span 2..3 while leaving mark at 0.
        let mut reader1 = SliceTokenReader::new(
            "neg.src",
            vec![tok_src("neg.src", "A", "a", 2, 3)],
            3,
        );
        let mut p1 = Parser::new(&mut reader1, Limits::default());
        let err1 = p1
            .lookahead_neg(|p| p.expect_kind("A").map(|_| ()), "not A")
            .expect_err("!A should fail on A");
        assert_eq!(p1.mark(), Mark::new(0));
        match err1 {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Parse);
                assert_eq!(d.span, Span::new("neg.src", 2, 3));
                assert_eq!(d.found.as_ref().map(|t| t.kind.as_str()), Some("A"));
                assert_eq!(d.expected, vec!["not A"]);
            }
            other => panic!("expected parse diagnostic, got {:?}", other),
        }

        // Case 2: input is B; !A succeeds, then C fails on B without leaking A
        // into the farthest expected set.
        let mut reader2 = SliceTokenReader::new(
            "neg.src",
            vec![tok_src("neg.src", "B", "b", 0, 1)],
            1,
        );
        let mut p2 = Parser::new(&mut reader2, Limits::default());
        p2.lookahead_neg(|p| p.expect_kind("A").map(|_| ()), "not A")
            .expect("!A should succeed on B");
        let _ = p2.expect_kind("C").expect_err("C should fail on B");
        let farthest = p2.farthest_diagnostic().expect("farthest diagnostic");
        assert_eq!(farthest.span, Span::new("neg.src", 0, 1));
        assert_eq!(farthest.expected, vec!["C"]);
        assert_eq!(farthest.found.as_ref().map(|t| t.kind.as_str()), Some("B"));
    }

    #[test]
    fn positive_lookahead_success_isolates_speculative_expected() {
        // On input B, &(A | B) succeeds; then C fails on B without leaking A.
        let mut reader = SliceTokenReader::new(
            "pos.src",
            vec![tok_src("pos.src", "B", "b", 0, 1)],
            1,
        );
        let mut p = Parser::new(&mut reader, Limits::default());
        p.lookahead_pos(|p| {
            let mut a = |p: &mut Parser<SliceTokenReader>| p.expect_kind("A").map(|_| ());
            let mut b = |p: &mut Parser<SliceTokenReader>| p.expect_kind("B").map(|_| ());
            p.choice_first(1, false, &mut [&mut a, &mut b])
        })
        .expect("&(A | B) should succeed on B");
        let _ = p.expect_kind("C").expect_err("C should fail on B");
        let farthest = p.farthest_diagnostic().expect("farthest diagnostic");
        assert_eq!(farthest.span, Span::new("pos.src", 0, 1));
        assert_eq!(farthest.expected, vec!["C"]);
        assert_eq!(farthest.found.as_ref().map(|t| t.kind.as_str()), Some("B"));
    }

    #[test]
    fn max_steps_bounds_empty_anyof_and_enter_rule() {
        let mut reader = SliceTokenReader::new("empty.src", Vec::new(), 0);
        let limits = Limits {
            max_steps: 1,
            max_depth: 0,
            lookahead: 1,
            unbounded_lookahead: false,
        };
        let mut p = Parser::new(&mut reader, limits);
        let mut e1 = |p: &mut Parser<SliceTokenReader>| p.enter_rule(|_| Ok(()));
        let mut e2 = |p: &mut Parser<SliceTokenReader>| p.enter_rule(|_| Ok(()));
        let mut e3 = |p: &mut Parser<SliceTokenReader>| p.enter_rule(|_| Ok(()));
        let err = p
            .choice_anyof(&mut [&mut e1, &mut e2, &mut e3])
            .expect_err("max_steps=1 must bound empty anyof/enter_rule work");
        match err {
            ParseError::Limit(e) => assert_eq!(e.stage, LimitStage::Parser),
            other => panic!("expected LimitError, got {:?}", other),
        }
        assert!(p.steps() > 1);
    }

    #[test]
    fn cst_fields_deterministic_order_and_unwrap_root() {
        let mut node = Node::new("pair", Span::new("test.prosa", 0, 5));
        let t_b = tok("IDENT", "b", 3, 4);
        let t_a = tok("IDENT", "a", 0, 1);
        node.add_field_token("zeta", t_b.clone());
        node.add_field_token("alpha", t_a.clone());
        let keys: Vec<&String> = node.fields.keys().collect();
        assert_eq!(keys, vec!["alpha", "zeta"]);

        let mut file = Node::new(KIND_FILE, Span::new("test.prosa", 0, 5));
        file.add_child(node.clone());
        let unwrapped = unwrap_root(file).expect("unwrap single");
        assert_eq!(unwrapped, node);

        let mut f1 = Node::new(KIND_FILE, Span::new("test.prosa", 0, 5));
        f1.add_child(Node::new("alt1", Span::new("test.prosa", 0, 5)));
        let mut f2 = Node::new(KIND_FILE, Span::new("test.prosa", 0, 5));
        f2.add_child(Node::new("alt2", Span::new("test.prosa", 0, 5)));
        let amb_root = Node::ambiguity(Span::new("test.prosa", 0, 5), vec![f1, f2]);
        let unwrapped_amb = unwrap_root(amb_root).expect("unwrap ambiguity");
        assert!(unwrapped_amb.is_ambiguity());
        assert_eq!(unwrapped_amb.children.len(), 2);
        assert_eq!(unwrapped_amb.children[0].kind, "alt1");
        assert_eq!(unwrapped_amb.children[1].kind, "alt2");
    }

    #[test]
    fn choice_first_commits_at_lookahead_budget() {
        let mut reader = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("C", "c", 2, 3)],
            3,
        );
        let mut p = Parser::new(&mut reader, Limits::default());
        let mut arm1 = |p: &mut Parser<SliceTokenReader>| -> Result<&'static str, ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("B")?;
            Ok("arm1")
        };
        let mut arm2 = |p: &mut Parser<SliceTokenReader>| -> Result<&'static str, ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("C")?;
            Ok("arm2")
        };
        let err = p
            .choice_first(0, false, &mut [&mut arm1, &mut arm2])
            .expect_err("committed arm1 should fail choice");
        match err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Parse);
                assert_eq!(d.span, Span::new("test.prosa", 2, 3));
                assert_eq!(d.expected, vec!["B"]);
            }
            other => panic!("expected parse diagnostic, got {:?}", other),
        }

        let mut reader2 = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("C", "c", 2, 3)],
            3,
        );
        let mut p2 = Parser::new(&mut reader2, Limits::default());
        let chosen = p2
            .choice_first(2, false, &mut [&mut arm1, &mut arm2])
            .expect("lookahead=2 should backtrack to arm2");
        assert_eq!(chosen, "arm2");
    }

    #[test]
    fn choice_longest_selects_longest_and_breaks_ties_by_order() {
        let mut reader = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("B", "b", 1, 2)],
            2,
        );
        let mut p = Parser::new(&mut reader, Limits::default());
        let mut short_arm = |p: &mut Parser<SliceTokenReader>| -> Result<&'static str, ParseError> {
            p.expect_kind("A")?;
            Ok("short")
        };
        let mut long_arm = |p: &mut Parser<SliceTokenReader>| -> Result<&'static str, ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("B")?;
            Ok("long")
        };
        let mut tie_arm = |p: &mut Parser<SliceTokenReader>| -> Result<&'static str, ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("B")?;
            Ok("tie")
        };
        let chosen = p
            .choice_longest(&mut [&mut short_arm, &mut long_arm, &mut tie_arm])
            .expect("longest choice");
        assert_eq!(chosen, "long");
        assert_eq!(p.mark(), Mark::new(2));
    }

    #[test]
    fn choice_anyof_single_vs_packed_and_different_endpoints() {
        let mut reader1 = SliceTokenReader::new("test.prosa", vec![tok("A", "a", 0, 1)], 1);
        let mut p1 = Parser::new(&mut reader1, Limits::default());
        let mut a1 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t = p.expect_kind("A")?;
            Ok(Node::new("only_a", t.span))
        };
        let mut b1 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t = p.expect_kind("B")?;
            Ok(Node::new("only_b", t.span))
        };
        let readings1 = p1.choice_anyof(&mut [&mut a1, &mut b1]).expect("anyof");
        let packed1 = pack_anyof_readings(readings1);
        assert_eq!(packed1.len(), 1);
        assert!(!packed1[0].value.is_ambiguity());
        assert_eq!(packed1[0].value.kind, "only_a");

        let mut reader2 = SliceTokenReader::new("test.prosa", vec![tok("A", "a", 0, 1)], 1);
        let mut p2 = Parser::new(&mut reader2, Limits::default());
        let mut same1 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t = p.expect_kind("A")?;
            Ok(Node::new("read1", t.span))
        };
        let mut same2 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t = p.expect_kind("A")?;
            Ok(Node::new("read2", t.span))
        };
        let readings2 = p2.choice_anyof(&mut [&mut same1, &mut same2]).expect("anyof");
        let packed2 = pack_anyof_readings(readings2);
        assert_eq!(packed2.len(), 1);
        assert!(packed2[0].value.is_ambiguity());
        assert_eq!(packed2[0].value.children.len(), 2);

        let mut reader3 = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("B", "b", 1, 2)],
            2,
        );
        let mut p3 = Parser::new(&mut reader3, Limits::default());
        let mut diff1 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t = p.expect_kind("A")?;
            Ok(Node::new("short_a", t.span))
        };
        let mut diff2 = |p: &mut Parser<SliceTokenReader>| -> Result<Node, ParseError> {
            let t1 = p.expect_kind("A")?;
            let t2 = p.expect_kind("B")?;
            Ok(Node::new("full_ab", t1.span.merge(&t2.span)))
        };
        let readings3 = p3.choice_anyof(&mut [&mut diff1, &mut diff2]).expect("anyof");
        let packed3 = pack_anyof_readings(readings3);
        assert_eq!(packed3.len(), 2);
        assert_eq!(packed3[0].end.mark, Mark::new(1));
        assert_eq!(packed3[1].end.mark, Mark::new(2));
    }

    #[test]
    fn execution_budgets_max_steps_and_max_depth() {
        let mut reader = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("B", "b", 1, 2)],
            2,
        );
        let limits = Limits {
            max_steps: 1,
            max_depth: 0,
            lookahead: 1,
            unbounded_lookahead: false,
        };
        let mut p = Parser::new(&mut reader, limits);
        p.expect_kind("A").expect("step 1 ok");
        let err = p.expect_kind("B").expect_err("step 2 exceeds max_steps");
        match err {
            ParseError::Limit(e) => assert_eq!(e.stage, LimitStage::Parser),
            other => panic!("expected LimitError, got {:?}", other),
        }

        let mut reader2 = SliceTokenReader::new("test.prosa", vec![tok("A", "a", 0, 1)], 1);
        let depth_limits = Limits {
            max_steps: 0,
            max_depth: 1,
            lookahead: 1,
            unbounded_lookahead: false,
        };
        let mut p2 = Parser::new(&mut reader2, depth_limits);
        let depth_err = p2
            .enter_rule(|p| p.enter_rule(|_| Ok(())))
            .expect_err("depth 2 exceeds max_depth 1");
        match depth_err {
            ParseError::Limit(e) => assert_eq!(e.stage, LimitStage::Parser),
            other => panic!("expected LimitError, got {:?}", other),
        }
    }

    #[test]
    fn structured_lex_and_parse_farthest_diagnostics() {
        let mut lex_reader = HostReader {
            source: "lex.src".to_string(),
            tokens: Vec::new(),
            input_len: 1,
            fail_at_byte: Some(0),
            discarded: Vec::new(),
            seen_requests: Vec::new(),
        };
        let mut p_lex = Parser::new(&mut lex_reader, Limits::default());
        let mut arm = |p: &mut Parser<HostReader>| p.expect_kind("A");
        let lex_err = p_lex
            .choice_first(1, false, &mut [&mut arm])
            .expect_err("lex error must propagate");
        match lex_err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Lex);
                assert_eq!(d.kind, DiagnosticKind::Lexical);
                assert_eq!(d.span, Span::new("lex.src", 0, 1));
            }
            other => panic!("expected lex diagnostic, got {:?}", other),
        }

        let mut reader = SliceTokenReader::new(
            "test.prosa",
            vec![tok("A", "a", 0, 1), tok("Z", "z", 2, 3)],
            3,
        );
        let mut p = Parser::new(&mut reader, Limits::default());
        let mut f1 = |p: &mut Parser<SliceTokenReader>| -> Result<(), ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("B")?;
            Ok(())
        };
        let mut f2 = |p: &mut Parser<SliceTokenReader>| -> Result<(), ParseError> {
            p.expect_kind("A")?;
            p.expect_kind("C")?;
            Ok(())
        };
        let err = p
            .choice_first(2, false, &mut [&mut f1, &mut f2])
            .expect_err("both arms fail at byte 2");
        match err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Parse);
                assert_eq!(d.span, Span::new("test.prosa", 2, 3));
                assert_eq!(d.expected, vec!["B", "C"]);
                assert_eq!(d.found.as_ref().map(|t| t.kind.as_str()), Some("Z"));
            }
            other => panic!("expected farthest parse diagnostic, got {:?}", other),
        }
    }
}
`

func TestRustRuntimeCompilesAndPasses(t *testing.T) {
	rustc, err := exec.LookPath("rustc")
	if err != nil {
		t.Skipf("rustc not found in PATH: %v", err)
	}

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "runtime_test.rs")
	binPath := filepath.Join(tmpDir, "runtime_test_bin")

	combined := rustgen.RuntimeSource() + "\n" + rustRuntimeTests
	if err := os.WriteFile(srcPath, []byte(combined), 0o600); err != nil {
		t.Fatalf("write combined rust test file: %v", err)
	}

	compileCmd := exec.Command(rustc, "--edition", "2021", "--test", "-D", "warnings", "-o", binPath, srcPath)
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("rustc compilation failed: %v\n%s", err, string(out))
	}

	runCmd := exec.Command(binPath, "--nocapture")
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rust unit tests failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "test result: ok.") {
		t.Fatalf("unexpected rust test output:\n%s", string(out))
	}
}
