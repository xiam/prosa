package traces

import (
	"reflect"
	"testing"

	p "github.com/xiam/leafkit/parser"
)

func TestChoiceTraces(t *testing.T) {
	tokens, err := Tokens("input", "color()")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 3 ||
		tokens[0].Kind != "Name" || tokens[0].Text != "color" || tokens[0].Span.Start != 0 || tokens[0].Span.End != 5 ||
		tokens[1].Text != "(" || tokens[1].Span.Start != 5 || tokens[1].Span.End != 6 ||
		tokens[2].Text != ")" || tokens[2].Span.Start != 6 || tokens[2].Span.End != 7 {
		t.Fatalf("color() tokens: %#v", tokens)
	}

	grammar := Grammar()
	grammar.Rules["hostStatement"] = HostStatement()
	grammar.Rules["hostSuffix"] = HostSuffix()
	grammar.Rules["hostTie"] = HostTie()
	for _, test := range []struct {
		rule   string
		input  string
		accept bool
		fields map[string][]string
	}{
		{"ProsaStatement", "color()", longest, map[string][]string{"callee": {"color"}}},
		{"ProsaStatement", "color=green", true, map[string][]string{"assigned": {"color"}, "value": {"green"}}},
		{"ProsaStatement", "color(", false, nil},
		{"ProsaStatement", "color() color", false, nil},
		{"ProsaSuffix", "color()", !longest, map[string][]string{"short": {"color"}}},
		{"ProsaTie", "color", true, map[string][]string{"first": {"color"}}},
		{"ProsaFields", "red,blue green=lime", longest, map[string][]string{"items": {"red", "blue", "green"}}},
		{"ProsaFields", "!", false, nil},
		{"ProsaFields", "! red", true, map[string][]string{"note": {"red"}}},
		{"ProsaFields", "", true, map[string][]string{}},
		{"hostStatement", "color()", true, map[string][]string{"callee": {"color"}}},
		{"hostSuffix", "color()", true, map[string][]string{"short": {"color"}}},
		{"hostTie", "color", true, map[string][]string{"first": {"color"}}},
	} {
		t.Run(test.rule+"/"+test.input, func(t *testing.T) {
			grammar.Start = test.rule
			tokens, err := Tokens("input", test.input)
			if err != nil {
				t.Fatal(err)
			}
			engine, err := p.Configure(grammar, Builders(), p.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			file, _, err := engine.Start(&tokenSource{"input", tokens, len(test.input)}, "").Run()
			if !test.accept {
				if err == nil {
					t.Fatalf("accepted %q", test.input)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(file.Children) != 1 {
				t.Fatalf("root children: %v", file.Children)
			}
			got := map[string][]string{}
			for name, values := range file.Children[0].Fields {
				for _, value := range values {
					if value.Token == nil {
						t.Fatalf("%s unexpectedly contains a node", name)
					}
					got[name] = append(got[name], value.Token.Text)
				}
			}
			if !reflect.DeepEqual(got, test.fields) {
				t.Fatalf("fields = %v, want %v", got, test.fields)
			}
		})
	}
}
