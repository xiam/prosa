package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func readBindingsFile(path string) (*gogen.Bindings, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	b, err := gogen.ReadBindings(file)
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return b, nil
}

func checkGo(args []string) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	in := flags.String("in", "", "entry grammar or rootless fragment")
	selected := flags.String("select", "", "declaration in a rootless fragment")
	entryRule := flags.String("entry-rule", "", "declaration in a rooted entry")
	bindings := flags.String("bindings", "", "typed JSON host bindings")
	choicePolicy := flags.String("choice-policy", "", "default LeafKit choice policy: first or longest")
	lexicalOnly := flags.Bool("lexical-only", false, "emit pure ByteScan class/pattern/token matchers without LeafKit runtime")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *in == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: prosa check -in FILE [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only]")
	}
	if *selected != "" && *entryRule != "" {
		return fmt.Errorf("select and entry-rule are mutually exclusive")
	}
	if *lexicalOnly {
		if *bindings != "" {
			return fmt.Errorf("lexical-only and bindings are mutually exclusive")
		}
		if *entryRule != "" {
			return fmt.Errorf("lexical-only and entry-rule are mutually exclusive")
		}
		if *choicePolicy != "" {
			return fmt.Errorf("choice-policy does not apply to lexical-only mode")
		}
	}
	var b *gogen.Bindings
	if *bindings != "" {
		var err error
		b, err = readBindingsFile(*bindings)
		if err != nil {
			var bindErr *gogen.BindingError
			if errors.As(err, &bindErr) {
				return fmt.Errorf("%s: %w", *bindings, err)
			}
			return err
		}
		if err := b.Validate(); err != nil {
			return fmt.Errorf("%s: %w", *bindings, err)
		}
	}
	program, err := fragments.Compile(*in, fragments.Options{Selected: *selected, External: b.External(), LexicalOnly: *lexicalOnly})
	if err != nil {
		return err
	}
	warnings, err := gogen.Check(program, gogen.Options{Package: "prosa_check", Bindings: b, EntryRule: *entryRule, ChoicePolicy: *choicePolicy, LexicalOnly: *lexicalOnly})
	if err != nil {
		var bindErr *gogen.BindingError
		if *bindings != "" && errors.As(err, &bindErr) {
			if bindErr.CheckMessage != "" {
				return fmt.Errorf("%s: %s", *bindings, bindErr.CheckMessage)
			}
			return fmt.Errorf("%s: %w", *bindings, err)
		}
		var diag *fragments.Diagnostic
		if errors.As(err, &diag) {
			return err
		}
		var entryErr *gogen.EntryRuleError
		if errors.As(err, &entryErr) {
			return fmt.Errorf("%s: %w", *in, err)
		}
		return err
	}
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, warning)
	}
	return nil
}

func generateGo(args []string) error {
	flags := flag.NewFlagSet("generate-go", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	in := flags.String("in", "", "entry grammar or rootless fragment")
	out := flags.String("out", "", "output Go file")
	pkg := flags.String("package", "", "caller-selected Go package")
	selected := flags.String("select", "", "declaration in a rootless fragment")
	entryRule := flags.String("entry-rule", "", "declaration in a rooted entry")
	bindings := flags.String("bindings", "", "typed JSON host bindings")
	choicePolicy := flags.String("choice-policy", "", "default LeafKit choice policy: first or longest")
	lexicalOnly := flags.Bool("lexical-only", false, "emit pure ByteScan class/pattern/token matchers without LeafKit runtime")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *in == "" || *out == "" || *pkg == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: prosa generate-go -in FILE -out FILE.go -package NAME [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only]")
	}
	if *selected != "" && *entryRule != "" {
		return fmt.Errorf("select and entry-rule are mutually exclusive")
	}
	if *lexicalOnly {
		if *bindings != "" {
			return fmt.Errorf("lexical-only and bindings are mutually exclusive")
		}
		if *entryRule != "" {
			return fmt.Errorf("lexical-only and entry-rule are mutually exclusive")
		}
		if *choicePolicy != "" {
			return fmt.Errorf("choice-policy does not apply to lexical-only mode")
		}
	}
	var b *gogen.Bindings
	if *bindings != "" {
		var err error
		b, err = readBindingsFile(*bindings)
		if err != nil {
			return err
		}
	}
	program, err := fragments.Compile(*in, fragments.Options{Selected: *selected, External: b.External(), LexicalOnly: *lexicalOnly})
	if err != nil {
		return err
	}
	code, err := gogen.Generate(program, gogen.Options{Package: *pkg, Bindings: b, EntryRule: *entryRule, ChoicePolicy: *choicePolicy, LexicalOnly: *lexicalOnly})
	if err != nil {
		return err
	}
	return os.WriteFile(*out, code, 0644)
}
