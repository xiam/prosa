//go:build calls_example

package main

import (
	"fmt"
	p "github.com/xiam/leafkit/parser"
	"github.com/xiam/leafkit/tree"
	"os"
)

type FunctionCall struct {
	envelope  tree.Envelope
	Name      p.Token
	Arguments []tree.Node
}

func (n *FunctionCall) Info() tree.Envelope { return n.envelope }
func (n *FunctionCall) Child(i int) (tree.Node, bool) {
	if i < 0 || i >= len(n.Arguments) {
		return nil, false
	}
	return n.Arguments[i], true
}

type Scalar struct {
	envelope tree.Envelope
	Token    p.Token
}

func (n *Scalar) Info() tree.Envelope       { return n.envelope }
func (*Scalar) Child(int) (tree.Node, bool) { return nil, false }

func builders() p.Builders[tree.Node] {
	return p.Builders[tree.Node]{
		Node: func(b p.Build[tree.Node]) (tree.Node, error) {
			switch b.Slot {
			case "call":
				n := &FunctionCall{envelope: tree.NewEnvelope(b.Kind, b.Span), Arguments: []tree.Node{}}
				for _, f := range b.Fields {
					if f.Name == "name" {
						n.Name, _ = f.Tokens.At(0)
					}
					if f.Name == "arguments" {
						n.Arguments = append(n.Arguments, f.Nodes...)
					}
				}
				return n, nil
			case "scalar":
				for _, f := range b.Fields {
					if f.Name == "value" {
						token, _ := f.Tokens.At(0)
						return &Scalar{tree.NewEnvelope(b.Kind, b.Span), token}, nil
					}
				}
			}
			return nil, fmt.Errorf("unexpected slot %q", b.Slot)
		},
		File: func(s tree.Span, children []tree.Node, _ []p.Trivia) (tree.Node, error) {
			return tree.NewContainer("file", s, children...), nil
		},
		Error: func(_ string, problem p.Problem) (tree.Node, error) { return nil, fmt.Errorf("parse: %v", problem) },
	}
}

// This small host scanner skips spaces at read time, preserving LeafKit's
// reduction spans (which can start before leading whitespace).
type source string

func (s source) Begin() (tree.SourceID, p.Mark) { return "calls", p.Mark{} }
func (source) DiscardBefore(int)                {}
func (s source) Read(m p.Mark, _ p.Request) (p.Read, error) {
	i := m.Byte
	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i == len(s) {
		return p.Read{Status: p.EndOfInput, Next: p.Mark{Byte: i}}, nil
	}

	start := i
	kind := p.TokenKind("punctuation")
	if s[i] >= 'a' && s[i] <= 'z' {
		kind = "name"
		for i < len(s) && s[i] >= 'a' && s[i] <= 'z' {
			i++
		}
	} else {
		i++
	}

	tok := p.Token{Kind: kind, Text: string(s[start:i]), Span: tree.Span{Source: "calls", Start: start, End: i}}
	return p.Read{Status: p.TokenReady, Token: tok, Next: p.Mark{Byte: i}}, nil
}

func parse(input string, limits p.Limits) (*FunctionCall, error) {
	rules := map[string]p.Rule{"entry": ProsaFunctionCall()}
	if err := ProsaRegisterRules(rules); err != nil {
		return nil, err
	}

	engine, err := p.Configure(p.Grammar{Start: "entry", Rules: rules}, builders(), limits)
	if err != nil {
		return nil, err
	}

	file, _, err := engine.Start(source(input), "").Run()
	if err != nil {
		return nil, err
	}

	child, ok := file.Child(0)
	if !ok {
		return nil, fmt.Errorf("missing call")
	}

	call, ok := child.(*FunctionCall)
	if !ok {
		return nil, fmt.Errorf("unexpected root %T", child)
	}
	return call, nil
}

func main() {
	input := "f(g(x), y)"
	if len(os.Args) > 1 {
		input = os.Args[1]
	}

	call, err := parse(input, p.Limits{Depth: 256, Steps: 100000})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s: %d arguments\n", call.Name.Text, len(call.Arguments))
}
