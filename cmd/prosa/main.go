package main

import (
	"fmt"
	"os"

	"github.com/xiam/prosa/fragments"
)

const cliUsage = "usage: prosa check -in FILE [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only] | link FILE | generate-go -in FILE -out FILE.go -package NAME [-select NAME | -entry-rule NAME] [-bindings FILE.json] [-choice-policy first|longest] [-lexical-only] | generate-rust -in FILE -out FILE.rs [-mode standalone|host] [-select NAME | -entry-rule NAME] [-choice-policy first|longest] [-lookahead N] [-unbounded-lookahead] [-max-input-bytes N] [-max-token-bytes N] [-max-steps N] [-max-depth N]"

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", cliUsage)
	}
	switch args[0] {
	case "check":
		return checkGo(args[1:])
	case "link":
		if len(args) != 2 {
			return fmt.Errorf("link requires one entry file")
		}
		p, err := fragments.Link(args[1], nil)
		if err != nil {
			return err
		}
		_, err = fmt.Print(p.Source())
		return err
	case "generate-go":
		return generateGo(args[1:])
	case "generate-rust":
		return generateRust(args[1:])
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], cliUsage)
	}
}
