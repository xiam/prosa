package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/xiam/prosa/codegenir"
	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/rustgen"
)

const generateRustUsage = "usage: prosa generate-rust -in FILE -out FILE.rs [-mode standalone|host] [-select NAME | -entry-rule NAME] [-choice-policy first|longest] [-lookahead N] [-unbounded-lookahead] [-max-input-bytes N] [-max-token-bytes N] [-max-steps N] [-max-depth N]"

func generateRust(args []string) error {
	flags := flag.NewFlagSet("generate-rust", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	in := flags.String("in", "", "entry grammar or rootless fragment")
	out := flags.String("out", "", "output Rust file")
	modeStr := flags.String("mode", string(codegenir.ModeStandalone), "generation mode: standalone or host")
	selected := flags.String("select", "", "declaration in a rootless fragment")
	entryRule := flags.String("entry-rule", "", "declaration in a rooted entry")
	choicePolicyStr := flags.String("choice-policy", "", "default choice policy: first or longest")
	lookahead := flags.Int("lookahead", 0, "default lookahead token budget (0 uses runtime default)")
	unboundedLookahead := flags.Bool("unbounded-lookahead", false, "allow unbounded lookahead backtracking")
	maxInputBytes := flags.Int("max-input-bytes", 0, "maximum input byte budget (0 leaves unbounded)")
	maxTokenBytes := flags.Int("max-token-bytes", 0, "maximum single-token byte budget (0 leaves unbounded)")
	maxSteps := flags.Int("max-steps", 0, "maximum parser step budget (0 uses runtime default)")
	maxDepth := flags.Int("max-depth", 0, "maximum parser recursion depth budget (0 uses runtime default)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *in == "" || *out == "" || flags.NArg() != 0 {
		return fmt.Errorf("%s", generateRustUsage)
	}
	if *selected != "" && *entryRule != "" {
		return fmt.Errorf("select and entry-rule are mutually exclusive")
	}

	var mode codegenir.Mode
	switch codegenir.Mode(*modeStr) {
	case "", codegenir.ModeStandalone:
		mode = codegenir.ModeStandalone
	case codegenir.ModeHost:
		mode = codegenir.ModeHost
	default:
		return fmt.Errorf("unsupported mode %q (expected standalone or host)", *modeStr)
	}

	var choicePolicy codegenir.ChoicePolicy
	switch codegenir.ChoicePolicy(*choicePolicyStr) {
	case "", codegenir.ChoiceFirst, codegenir.ChoiceLongest:
		choicePolicy = codegenir.ChoicePolicy(*choicePolicyStr)
	default:
		return fmt.Errorf("unsupported choice-policy %q (expected first or longest)", *choicePolicyStr)
	}

	if *lookahead < 0 {
		return fmt.Errorf("lookahead must be non-negative")
	}
	if *maxInputBytes < 0 {
		return fmt.Errorf("max-input-bytes must be non-negative")
	}
	if *maxTokenBytes < 0 {
		return fmt.Errorf("max-token-bytes must be non-negative")
	}
	if *maxSteps < 0 {
		return fmt.Errorf("max-steps must be non-negative")
	}
	if *maxDepth < 0 {
		return fmt.Errorf("max-depth must be non-negative")
	}
	if mode == codegenir.ModeHost {
		if *maxInputBytes > 0 {
			return fmt.Errorf("max-input-bytes applies only to standalone mode")
		}
		if *maxTokenBytes > 0 {
			return fmt.Errorf("max-token-bytes applies only to standalone mode")
		}
	}

	program, err := fragments.Compile(*in, fragments.Options{Selected: *selected})
	if err != nil {
		return err
	}

	err = rustgen.GenerateFile(program, *out, rustgen.Options{
		Mode:         mode,
		EntryRule:    *entryRule,
		ChoicePolicy: choicePolicy,
		Budgets: codegenir.Budgets{
			DefaultLookahead:   *lookahead,
			UnboundedLookahead: *unboundedLookahead,
			MaxInputBytes:      *maxInputBytes,
			MaxTokenBytes:      *maxTokenBytes,
			MaxSteps:           *maxSteps,
			MaxDepth:           *maxDepth,
		},
	})
	if err != nil {
		var entryErr *codegenir.EntryRuleError
		if errors.As(err, &entryErr) {
			return fmt.Errorf("%s: %w", *in, err)
		}
		return err
	}
	return nil
}
