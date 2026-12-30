package rustgen_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiam/prosa/codegenir"
	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/rustgen"
)

func loadProgram(t *testing.T, src string) *fragments.Program {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "grammar.prosa")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("write grammar: %v", err)
	}
	prog, err := fragments.Compile(path, fragments.Options{})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return prog
}

func compileAndRunRust(t *testing.T, generated []byte, testMod string) {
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

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "parser_test.rs")
	binPath := filepath.Join(tmpDir, "parser_test_bin")

	combined := string(generated) + "\n" + testMod
	if err := os.WriteFile(srcPath, []byte(combined), 0o600); err != nil {
		t.Fatalf("write rust source: %v", err)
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

func TestStandaloneDFALexerAndParser(t *testing.T) {
	prog := loadProgram(t, `language Sample
skip WS = (" " | "\t" | "\n")+
token IDENT = ([a-z] | "α" | "β") ([a-z] | [0-9] | "α" | "β")*
token NUM = [0-9]+

root assign = IDENT->name "=" NUM->value ";"
`)
	src, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	compileAndRunRust(t, src, `
#[cfg(test)]
mod generated_tests {
    use super::*;

    #[test]
    fn parses_tokens_skips_literals_and_utf8_spans() {
        let input = "  αβ1 = 42 ; ";
        let node = parse_str("sample.prosa", input).expect("parse ok");
        assert_eq!(node.kind, "assign");
        assert_eq!(node.tokens.len(), 4);
        assert_eq!(node.tokens[0].kind, "IDENT");
        assert_eq!(node.tokens[0].text, "αβ1");
        assert_eq!(node.tokens[0].span, Span::new("sample.prosa", 2, 7));
        assert_eq!(node.tokens[1].text, "=");
        assert_eq!(node.tokens[2].kind, "NUM");
        assert_eq!(node.tokens[2].text, "42");
        assert_eq!(node.tokens[3].text, ";");
        assert_eq!(node.span, Span::new("sample.prosa", 2, 14));
        assert_eq!(node.fields.get("name").map(|v| v.len()), Some(1));
        assert_eq!(node.fields.get("value").map(|v| v.len()), Some(1));
    }

    #[test]
    fn rejects_invalid_utf8_and_unrecognized_bytes() {
        let err = parse_bytes("bad.prosa", &[0x61, 0xff, 0x62]).expect_err("invalid utf8");
        match err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Lex);
                assert_eq!(d.span, Span::new("bad.prosa", 1, 2));
            }
            other => panic!("expected lex diagnostic, got {:?}", other),
        }

        let err2 = parse_str("bad.prosa", "a @ 1;").expect_err("unrecognized byte");
        match err2 {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Lex);
                assert_eq!(d.span, Span::new("bad.prosa", 2, 3));
            }
            other => panic!("expected lex diagnostic, got {:?}", other),
        }
    }
}
`)
}

func TestHostBoundTokenReaderMode(t *testing.T) {
	prog := loadProgram(t, `language HostDemo
token IDENT = [a-z]+
token NUM = [0-9]+

root pair = IDENT->key ":" NUM->val
`)
	src, err := rustgen.Generate(prog, rustgen.Options{
		Mode: codegenir.ModeHost,
	})
	if err != nil {
		t.Fatalf("Generate host mode: %v", err)
	}
	if strings.Contains(string(src), "struct DfaTokenReader") {
		t.Fatalf("host mode should not emit DfaTokenReader")
	}

	compileAndRunRust(t, src, `
#[cfg(test)]
mod host_tests {
    use super::*;

    #[test]
    fn parses_from_host_token_reader() {
        let tokens = vec![
            Token::new("IDENT", "port", Span::new("host://cfg", 0, 4)),
            Token::new("$literal0", ":", Span::new("host://cfg", 4, 5)),
            Token::new("NUM", "8080", Span::new("host://cfg", 6, 10)),
        ];
        let mut reader = SliceTokenReader::new("host://cfg", tokens, 10);
        let node = parse_reader(&mut reader).expect("host parse ok");
        assert_eq!(node.kind, "pair");
        assert_eq!(node.span, Span::new("host://cfg", 0, 10));
        assert_eq!(node.fields.get("key").map(|v| v.len()), Some(1));
        assert_eq!(node.fields.get("val").map(|v| v.len()), Some(1));
    }
}
`)
}

func TestChoicesAnyofExprListsPredicatesBudgetsAndDiagnostics(t *testing.T) {
	// 1. first choice + lookahead budget + predicates + recursive list
	prog1 := loadProgram(t, `language Features
skip WS = (" " | "\t" | "\n")+
token IDENT = [a-z]+
token NUM = [0-9]+

node list = list "," IDENT | IDENT
node guarded = &IDENT !("end") IDENT
node choice_first = IDENT NUM | IDENT IDENT
root doc = guarded ":" list ";" choice_first
`)
	src1, err := rustgen.Generate(prog1, rustgen.Options{
		Budgets: codegenir.Budgets{
			DefaultLookahead: 2,
		},
	})
	if err != nil {
		t.Fatalf("Generate prog1: %v", err)
	}
	compileAndRunRust(t, src1, `
#[cfg(test)]
mod feature_tests {
    use super::*;

    #[test]
    fn parses_predicates_recursive_list_and_lookahead_choice() {
        let node = parse_str("f.prosa", "alpha : a, b, c ; x y").expect("ok");
        assert_eq!(node.kind, "doc");
        assert_eq!(node.children.len(), 3);
        assert_eq!(node.children[0].kind, "guarded");
        assert_eq!(node.children[1].kind, "list");
        assert_eq!(node.children[1].tokens.len(), 5);
        assert_eq!(node.children[2].kind, "choice_first");
    }

    #[test]
    fn negative_predicate_rejects_forbidden_literal() {
        let err = parse_str("f.prosa", "end : a ; x y").expect_err("neg predicate");
        match err {
            ParseError::Diagnostic(d) => {
                assert_eq!(d.stage, DiagnosticStage::Parse);
                assert_eq!(d.span, Span::new("f.prosa", 0, 3));
            }
            other => panic!("expected parse diagnostic, got {:?}", other),
        }
    }

    #[test]
    fn enforces_max_steps_budget() {
        let limits = Limits {
            max_steps: 2,
            max_depth: 0,
            lookahead: 2,
            unbounded_lookahead: false,
        };
        let err = parse_str_with_limits("f.prosa", "alpha : a, b ; x y", limits)
            .expect_err("step budget");
        match err {
            ParseError::Limit(e) => assert_eq!(e.stage, LimitStage::Parser),
            other => panic!("expected parser limit error, got {:?}", other),
        }
    }
}
`)

	// 2. longest choice
	progLongest := loadProgram(t, `language LongestDemo
skip WS = (" " | "\t")+
token IDENT = [a-z]+
root top = IDENT | IDENT IDENT
`)
	srcLongest, err := rustgen.Generate(progLongest, rustgen.Options{
		ChoicePolicy: codegenir.ChoiceLongest,
	})
	if err != nil {
		t.Fatalf("Generate longest: %v", err)
	}
	compileAndRunRust(t, srcLongest, `
#[cfg(test)]
mod longest_tests {
    use super::*;

    #[test]
    fn longest_choice_selects_longer_arm() {
        let node = parse_str("l.prosa", "foo bar").expect("longest ok");
        assert_eq!(node.tokens.len(), 2);
    }
}
`)

	// 3. anyof ambiguous readings
	progAnyof := loadProgram(t, `language AnyofDemo
skip WS = (" " | "\t")+
token IDENT = [a-z]+

node alpha = IDENT
node beta = IDENT
anyof item = alpha | beta
root doc = item
`)
	srcAnyof, err := rustgen.Generate(progAnyof, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate anyof: %v", err)
	}
	compileAndRunRust(t, srcAnyof, `
#[cfg(test)]
mod anyof_tests {
    use super::*;

    #[test]
    fn packs_ambiguous_anyof_readings() {
        let node = parse_str("a.prosa", "hello").expect("anyof ok");
        assert_eq!(node.kind, "doc");
        assert_eq!(node.children.len(), 1);
        let amb = &node.children[0];
        assert!(amb.is_ambiguity());
        assert_eq!(amb.children.len(), 2);
    }
}
`)

	// 4. expr precedence & postfix tails
	progExpr := loadProgram(t, `language ExprDemo
skip WS = (" " | "\t")+
token NUM = [0-9]+

node arg = NUM
node call_tail = arg ")"

expr calc = {
  atom NUM;
  prefix 30 "-";
  infix left 10 "+";
  infix left 20 "*";
  postfix 40 "(" tail call_tail;
}

root top = calc
`)
	srcExpr, err := rustgen.Generate(progExpr, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate expr: %v", err)
	}
	compileAndRunRust(t, srcExpr, `
#[cfg(test)]
mod expr_tests {
    use super::*;

    #[test]
    fn parses_precedence_prefix_infix_and_postfix_tail() {
        let node = parse_str("e.prosa", "-1 + 2 * 3(4)").expect("expr ok");
        assert_eq!(node.kind, "top");
        assert_eq!(node.children.len(), 1);
        let add = &node.children[0];
        assert_eq!(add.tokens[0].text, "+");
        assert_eq!(add.children.len(), 2);
        assert_eq!(add.children[0].tokens[0].text, "-");
        let mul = &add.children[1];
        assert_eq!(mul.tokens[0].text, "*");
        let call = &mul.children[1];
        assert_eq!(call.tokens[0].text, "(");
    }
}
`)
}

func TestUnsupportedRefusalLeavesExistingFileUntouched(t *testing.T) {
	prog := loadProgram(t, `language RefusalDemo
token IDENT = [a-z]+
root top = IDENT
`)
	dir := t.TempDir()
	outPath := filepath.Join(dir, "existing.rs")
	sentinel := []byte("// sentinel content\n")
	if err := os.WriteFile(outPath, sentinel, 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	// Unsupported mode refusal
	err := rustgen.GenerateFile(prog, outPath, rustgen.Options{
		Mode: codegenir.ModeLexicalOnly,
	})
	if err == nil {
		t.Fatalf("expected error for unsupported mode")
	}
	got, readErr := os.ReadFile(outPath)
	if readErr != nil {
		t.Fatalf("read sentinel: %v", readErr)
	}
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("existing file was modified on refusal")
	}

	// Source-located lowering refusal (anyof as entry rule)
	badProg := loadProgram(t, `language BadEntry
token IDENT = [a-z]+
anyof top = IDENT | IDENT
root doc = top
`)
	err = rustgen.GenerateFile(badProg, outPath, rustgen.Options{EntryRule: "top"})
	if err == nil {
		t.Fatalf("expected error for anyof entry rule")
	}
	got, _ = os.ReadFile(outPath)
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("existing file was modified on lowering refusal")
	}
}

func TestGenerateDeterminism(t *testing.T) {
	prog := loadProgram(t, `language DetDemo
skip WS = (" " | "\t" | "\n")+
token IDENT = [a-z]+
token NUM = [0-9]+

node list = list "," IDENT | IDENT
root top = list "=" NUM
`)
	first, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("first Generate: %v", err)
	}
	second, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("second Generate: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("Generate output is not byte-identical across runs")
	}
}

func TestNestedAnyofOptionalAndChoice(t *testing.T) {
	// root top = item?
	progOpt := loadProgram(t, `language AnyofOpt
skip WS = (" " | "\t")+
token ID = [a-z]+
node a = ID
node b = ID
anyof item = a | b
root top = item?
`)
	srcOpt, err := rustgen.Generate(progOpt, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate anyof opt: %v", err)
	}
	compileAndRunRust(t, srcOpt, `
#[cfg(test)]
mod anyof_opt_tests {
    use super::*;

    #[test]
    fn parses_present_and_absent_anyof_optional() {
        let node = parse_str("o.prosa", "abc").expect("present ok");
        assert_eq!(node.kind, "top");
        assert_eq!(node.children.len(), 1);
        assert!(node.children[0].is_ambiguity());
        assert_eq!(node.children[0].children.len(), 2);

        let empty = parse_str("o.prosa", "").expect("empty ok");
        assert_eq!(empty.kind, "top");
        assert!(empty.children.is_empty());
    }
}
`)

	// root top = item | "!"
	progChoice := loadProgram(t, `language AnyofChoice
skip WS = (" " | "\t")+
token ID = [a-z]+
node a = ID
node b = ID
anyof item = a | b
root top = item | "!"
`)
	srcChoice, err := rustgen.Generate(progChoice, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate anyof choice: %v", err)
	}
	compileAndRunRust(t, srcChoice, `
#[cfg(test)]
mod anyof_choice_tests {
    use super::*;

    #[test]
    fn parses_anyof_or_literal_choice() {
        let node = parse_str("c.prosa", "abc").expect("anyof arm ok");
        assert!(node.children[0].is_ambiguity());

        let bang = parse_str("c.prosa", "!").expect("literal arm ok");
        assert_eq!(bang.tokens.len(), 1);
        assert_eq!(bang.tokens[0].text, "!");
    }
}
`)
}

func TestUnicodeLiteralEscapingU00A0(t *testing.T) {
	prog := loadProgram(t, "language NbspDemo\ntoken ID = [a-z]+\nroot top = ID \"\u00a0\" ID\n")
	src, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate U+00A0: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod nbsp_tests {
    use super::*;

    #[test]
    fn matches_quoted_u00a0_literal() {
        let node = parse_str("u.prosa", "foo\u{00a0}bar").expect("u00a0 ok");
        assert_eq!(node.tokens.len(), 3);
        assert_eq!(node.tokens[1].text, "\u{00a0}");
    }
}
`)
}

func TestMaxTokenBytesBudget(t *testing.T) {
	prog := loadProgram(t, `language TokenLimitDemo
token WORD = [a-z]+
root top = WORD
`)
	src, err := rustgen.Generate(prog, rustgen.Options{
		Budgets: codegenir.Budgets{
			MaxTokenBytes: 2,
		},
	})
	if err != nil {
		t.Fatalf("Generate MaxTokenBytes: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod token_limit_tests {
    use super::*;

    #[test]
    fn rejects_token_exceeding_max_token_bytes() {
        let ok = parse_str("t.prosa", "ab").expect("2-byte token ok");
        assert_eq!(ok.tokens[0].text, "ab");

        let err = parse_str("t.prosa", "abc").expect_err("3-byte token exceeds limit");
        match err {
            ParseError::Limit(e) => assert_eq!(e.stage, LimitStage::Scanner),
            other => panic!("expected scanner limit error, got {:?}", other),
        }
    }
}
`)
}

func TestNonAssocInfixAllowsWeakerOperators(t *testing.T) {
	prog := loadProgram(t, `language NonAssocDemo
skip WS = (" " | "\t")+
token NUM = [0-9]+

expr calc = {
  atom NUM;
  infix left 10 "+";
  infix nonassoc 20 "=";
}

root top = calc
`)
	src, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate nonassoc: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod nonassoc_tests {
    use super::*;

    #[test]
    fn accepts_weaker_operator_after_nonassoc_and_rejects_chain() {
        let ok = parse_str("n.prosa", "1=2+3").expect("1=2+3 ok");
        assert_eq!(ok.children[0].tokens[0].text, "+");
        assert_eq!(ok.children[0].children[0].tokens[0].text, "=");

        let err = parse_str("n.prosa", "1=2=3").expect_err("1=2=3 must fail");
        match err {
            ParseError::Diagnostic(d) => assert_eq!(d.stage, DiagnosticStage::Parse),
            other => panic!("expected parse diagnostic, got {:?}", other),
        }
    }
}
`)
}

func TestRuntimeLookaheadLimitsAndRuleOverride(t *testing.T) {
	prog := loadProgram(t, `language LookaheadDemo
skip WS = (" " | "\t")+
token ID = [a-z]+
token NUM = [0-9]+

node pinned = ID NUM | ID ID
node dynamic = ID NUM | ID ID
root top = pinned ";" dynamic
`)
	// Find pinned's identity for an explicit per-rule lookahead override of 1.
	var pinnedID fragments.Identity
	for _, d := range prog.AllDeclarations {
		if d.Name == "pinned" {
			pinnedID = d.ID
			break
		}
	}
	src, err := rustgen.Generate(prog, rustgen.Options{
		RulePolicies: map[fragments.Identity]codegenir.RulePolicy{
			pinnedID: {
				ChoicePolicy: codegenir.ChoiceFirst,
				Lookahead:    1,
			},
		},
	})
	if err != nil {
		t.Fatalf("Generate lookahead: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod lookahead_tests {
    use super::*;

    #[test]
    fn honors_runtime_lookahead_and_preserves_explicit_rule_override() {
        // Default lookahead=1 fails on dynamic "a b" because arm 1 commits after "a".
        assert!(parse_str("k.prosa", "a 1 ; a b").is_err());

        // Runtime lookahead=2 allows dynamic "a b" while pinned "a 1" succeeds.
        let lim2 = Limits {
            max_steps: 0,
            max_depth: 0,
            lookahead: 2,
            unbounded_lookahead: false,
        };
        assert!(parse_str_with_limits("k.prosa", "a 1 ; a b", lim2).is_ok());

        // Runtime unbounded_lookahead=true also allows dynamic "a b".
        let lim_unbounded = Limits {
            max_steps: 0,
            max_depth: 0,
            lookahead: 1,
            unbounded_lookahead: true,
        };
        assert!(parse_str_with_limits("k.prosa", "a 1 ; a b", lim_unbounded).is_ok());

        // Explicit per-rule override (pinned lookahead=1) is preserved even when runtime is unbounded.
        assert!(parse_str_with_limits("k.prosa", "a b ; a b", lim_unbounded).is_err());
    }
}
`)
}

func TestOrderedChoiceAndLookaheadInAnyofReachingRules(t *testing.T) {
	// (a) root top = item | ID on "abc" -> single top node containing ambiguity from item, NOT root ambiguity
	progA := loadProgram(t, `language AnyofOrderedA
skip WS = (" " | "\t")+
token ID = [a-z]+
node a = ID
node b = ID
anyof item = a | b
root top = item | ID
`)
	srcA, err := rustgen.Generate(progA, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate progA: %v", err)
	}
	compileAndRunRust(t, srcA, `
#[cfg(test)]
mod anyof_ordered_a_tests {
    use super::*;

    #[test]
    fn ordered_choice_commits_to_item_without_root_ambiguity() {
        let node = parse_str("a.prosa", "abc").expect("ok");
        assert_eq!(node.kind, "top");
        assert!(!node.is_ambiguity());
        assert_eq!(node.children.len(), 1);
        assert!(node.children[0].is_ambiguity());
        assert_eq!(node.children[0].children.len(), 2);
    }
}
`)

	// (b) Grouped choice inside anyof arm obeys ordered choice (first capture only)
	progB := loadProgram(t, `language AnyofGroupedB
token A = "a"
anyof Pick = (A->left | A->right)
root top = Pick
`)
	srcB, err := rustgen.Generate(progB, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate progB: %v", err)
	}
	compileAndRunRust(t, srcB, `
#[cfg(test)]
mod anyof_grouped_b_tests {
    use super::*;

    #[test]
    fn grouped_choice_inside_anyof_obeys_ordered_choice() {
        let node = parse_str("b.prosa", "a").expect("ok");
        assert_eq!(node.kind, "top");
        assert_eq!(node.children.len(), 1);
        let pick = &node.children[0];
        assert_eq!(pick.kind, "Pick");
        assert!(!pick.is_ambiguity());
        assert!(pick.fields.contains_key("left"));
        assert!(!pick.fields.contains_key("right"));
    }
}
`)

	// (c) root top = item NUM | ID ID on "one two"
	progC := loadProgram(t, `language AnyofLookaheadC
skip WS = (" " | "\t")+
token ID = [a-z]+
token NUM = [0-9]+
node a = ID
node b = ID
anyof item = a | b
root top = item NUM | ID ID
`)
	srcC, err := rustgen.Generate(progC, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate progC: %v", err)
	}
	compileAndRunRust(t, srcC, `
#[cfg(test)]
mod anyof_lookahead_c_tests {
    use super::*;

    #[test]
    fn honors_lookahead_commitment_in_anyof_reaching_choice() {
        // Default 1-token lookahead commits to arm 1 after "one" and fails expecting NUM.
        let err = parse_str("c.prosa", "one two").expect_err("1-token lookahead must commit");
        match err {
            ParseError::Diagnostic(d) => assert_eq!(d.stage, DiagnosticStage::Parse),
            other => panic!("expected parse diagnostic, got {:?}", other),
        }

        // 2-token runtime lookahead allows backtracking to ID ID.
        let lim2 = Limits {
            max_steps: 0,
            max_depth: 0,
            lookahead: 2,
            unbounded_lookahead: false,
        };
        let ok = parse_str_with_limits("c.prosa", "one two", lim2).expect("2-token lookahead ok");
        assert_eq!(ok.kind, "top");
        assert_eq!(ok.tokens.len(), 2);
    }
}
`)
}

func TestExprMaxInt32PrecedenceBoundary(t *testing.T) {
	prog := loadProgram(t, `language MaxPrecDemo
skip WS = (" " | "\t")+
token NUM = [0-9]+

expr calc = {
  atom NUM;
  infix left 2147483647 "+";
}

root top = calc
`)
	src, err := rustgen.Generate(prog, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate max int32 prec: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod max_prec_tests {
    use super::*;

    #[test]
    fn compiles_and_parses_max_i32_precedence() {
        let node = parse_str("m.prosa", "1 + 2 + 3").expect("max i32 prec ok");
        assert_eq!(node.kind, "top");
        assert_eq!(node.children[0].tokens[0].text, "+");
    }
}
`)
}

func TestLongestChoiceInsideAnyofAndMaxInt64Precedence(t *testing.T) {
	// 1. Longest choice inside anyof arm
	progLongest := loadProgram(t, `language AnyofLongest
anyof pick = ("a" | "a" "b") | "a" "b"
root top = pick
`)
	srcLongest, err := rustgen.Generate(progLongest, rustgen.Options{
		ChoicePolicy: codegenir.ChoiceLongest,
	})
	if err != nil {
		t.Fatalf("Generate anyof longest: %v", err)
	}
	compileAndRunRust(t, srcLongest, `
#[cfg(test)]
mod anyof_longest_tests {
    use super::*;

    #[test]
    fn longest_grouped_choice_picks_two_token_arm_while_anyof_retains_alternatives() {
        let node = parse_str("al.prosa", "ab").expect("ab ok");
        assert_eq!(node.kind, "top");
        let amb = &node.children[0];
        assert!(amb.is_ambiguity());
        assert_eq!(amb.children.len(), 2);
        assert_eq!(amb.children[0].tokens.len(), 2);
        assert_eq!(amb.children[1].tokens.len(), 2);
    }
}
`)

	// 2. MaxInt64 precedence boundary
	progMax64 := loadProgram(t, `language MaxInt64PrecDemo
skip WS = (" " | "\t")+
token NUM = [0-9]+

expr calc = {
  atom NUM;
  infix left 9223372036854775807 "+";
}

root top = calc
`)
	srcMax64, err := rustgen.Generate(progMax64, rustgen.Options{})
	if err != nil {
		t.Fatalf("Generate max int64 prec: %v", err)
	}
	compileAndRunRust(t, srcMax64, `
#[cfg(test)]
mod max_i64_prec_tests {
    use super::*;

    #[test]
    fn compiles_and_preserves_left_grouping_at_i64_max() {
        let node = parse_str("m64.prosa", "1 + 2 + 3").expect("max i64 prec ok");
        assert_eq!(node.kind, "top");
        let outer = &node.children[0];
        assert_eq!(outer.tokens[0].text, "+");
        // Left-associative: (1 + 2) + 3 -> left child is "+", right child is "3"
        assert_eq!(outer.children[0].tokens[0].text, "+");
        assert_eq!(outer.children[1].tokens[0].text, "3");
    }
}
`)
}

func TestAnyofLongestNoShorterExitsAndNestedFirstLookaheadRestore(t *testing.T) {
	// 1. Grouped longest choice must not forward shorter exits to continuation
	progLongest := loadProgram(t, `language AnyofLongestFilter
anyof pick = ("a" "b"? | "c") | "d"
root top = pick "b"
`)
	srcLongest, err := rustgen.Generate(progLongest, rustgen.Options{
		ChoicePolicy: codegenir.ChoiceLongest,
	})
	if err != nil {
		t.Fatalf("Generate anyof longest filter: %v", err)
	}
	compileAndRunRust(t, srcLongest, `
#[cfg(test)]
mod anyof_longest_filter_tests {
    use super::*;

    #[test]
    fn longest_arm_drops_shorter_exits() {
        assert!(parse_str("lf.prosa", "ab").is_err());
        let ok = parse_str("lf.prosa", "abb").expect("abb ok");
        assert_eq!(ok.kind, "top");
        assert_eq!(ok.tokens.len(), 1);
        assert_eq!(ok.tokens[0].text, "b");
    }
}
`)

	// 2. Failed nested first trials restore entry state so outer lookahead budget is not spent
	progNested := loadProgram(t, `language AnyofNestedFirst
anyof pick = ("p" ("a" "b" | "a" "c") | "p" "a" "d") | "x"
root top = pick
`)
	srcNested, err := rustgen.Generate(progNested, rustgen.Options{
		Budgets: codegenir.Budgets{
			DefaultLookahead: 2,
		},
	})
	if err != nil {
		t.Fatalf("Generate anyof nested first: %v", err)
	}
	compileAndRunRust(t, srcNested, `
#[cfg(test)]
mod anyof_nested_first_tests {
    use super::*;

    #[test]
    fn nested_first_failure_restores_state_for_outer_choice() {
        let ok = parse_str("nf.prosa", "pad").expect("pad ok via second outer arm");
        assert_eq!(ok.kind, "top");
        assert_eq!(ok.children[0].tokens.len(), 3);
    }
}
`)
}

func TestAnyofLongestTiedDerivationPicksEarliest(t *testing.T) {
	prog := loadProgram(t, `language Tied
node left = "a"
node right = "a"
anyof pick = (left? right? | "c") | "d"
root top = pick
`)
	src, err := rustgen.Generate(prog, rustgen.Options{
		ChoicePolicy: codegenir.ChoiceLongest,
	})
	if err != nil {
		t.Fatalf("Generate Tied: %v", err)
	}
	compileAndRunRust(t, src, `
#[cfg(test)]
mod tied_longest_tests {
    use super::*;

    #[test]
    fn longest_tied_derivations_keep_single_earliest_reading() {
        let node = parse_str("tied.prosa", "a").expect("a ok");
        assert_eq!(node.kind, "top");
        assert_eq!(node.children.len(), 1);
        let pick = &node.children[0];
        assert_eq!(pick.kind, "pick");
        assert!(!pick.is_ambiguity());
        assert_eq!(pick.children.len(), 1);
        assert_eq!(pick.children[0].kind, "left");
    }
}
`)
}
