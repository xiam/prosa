package rustgen

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/scannerdfa"
)

// Options configures Rust lexer and parser code generation.
type Options struct {
	// Mode selects standalone (table-driven DFA lexer + parser) or host-bound
	// (parser wired to a caller-supplied TokenReader). Empty defaults to
	// codegenir.ModeStandalone.
	Mode codegenir.Mode
	// EntryRule optionally selects a declaration in Program.Files[0] as entry.
	EntryRule string
	// ChoicePolicy selects the default choice policy ("", "first", or "longest").
	ChoicePolicy codegenir.ChoicePolicy
	// RulePolicies optionally overrides per-declaration choice/lookahead policy.
	RulePolicies map[f.Identity]codegenir.RulePolicy
	// Budgets carries optional execution and lookahead budgets.
	Budgets codegenir.Budgets
	// DFAOptions optionally bounds DFA construction in standalone mode.
	DFAOptions scannerdfa.Options
}

// Generate lowers program via codegenir, compiles lexical rules via scannerdfa
// in standalone mode, and emits deterministic, warning-free Rust 2021 source.
func Generate(program *f.Program, opts Options) ([]byte, error) {
	if program == nil {
		return nil, fmt.Errorf("rustgen: program is nil")
	}

	mode := opts.Mode
	if mode == "" {
		mode = codegenir.ModeStandalone
	}
	switch mode {
	case codegenir.ModeStandalone, codegenir.ModeHost:
	default:
		return nil, fmt.Errorf("rustgen: unsupported mode %q", mode)
	}

	mod, err := codegenir.Lower(program, codegenir.Options{
		Mode:         mode,
		EntryRule:    opts.EntryRule,
		ChoicePolicy: opts.ChoicePolicy,
		RulePolicies: opts.RulePolicies,
		Budgets:      opts.Budgets,
	})
	if err != nil {
		return nil, err
	}
	if mod.Entry == nil {
		return nil, fmt.Errorf("rustgen: grammar has no entry rule")
	}

	var dfaTable *scannerdfa.Table
	if mode == codegenir.ModeStandalone {
		dfaTable, err = scannerdfa.CompileProgram(mod.Program, opts.DFAOptions)
		if err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	buf.WriteString("#![allow(dead_code)]\n\n")
	buf.WriteString(runtimeSource)
	buf.WriteString("\n")

	if mode == codegenir.ModeStandalone {
		emitDFA(&buf, dfaTable, mod.Budgets)
	}

	if err := emitParser(&buf, mod, mode, opts.RulePolicies); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// GenerateFile generates Rust source for program and writes it to outPath.
// If generation fails, outPath is not created or modified.
func GenerateFile(program *f.Program, outPath string, opts Options) error {
	src, err := Generate(program, opts)
	if err != nil {
		return err
	}
	dir := filepath.Dir(outPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("rustgen: create output directory: %w", err)
		}
	}
	if err := os.WriteFile(outPath, src, 0o600); err != nil {
		return fmt.Errorf("rustgen: write output file: %w", err)
	}
	return nil
}
