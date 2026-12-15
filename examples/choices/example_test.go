package choices_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/xiam/prosa/fragments"
	"github.com/xiam/prosa/gogen"
)

func TestChoiceTraces(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"go.mod", "go.sum"} {
		copyFile(t, filepath.Join("..", "..", name), filepath.Join(dir, name))
	}

	defaultParser := generate(t, "choices.prosa", "Example", gogen.Options{Package: "traces"})
	explicitFirst := generate(t, "choices.prosa", "Example", gogen.Options{Package: "traces", ChoicePolicy: "first"})
	if !bytes.Equal(defaultParser, explicitFirst) {
		t.Fatal("the default and explicit first produced different Go source")
	}

	bindingsFile, err := os.Open("choices.bindings.json")
	if err != nil {
		t.Fatal(err)
	}
	defer bindingsFile.Close()
	bindings, err := gogen.ReadBindings(bindingsFile)
	if err != nil {
		t.Fatal(err)
	}

	longestParser := generate(t, "choices.prosa", "Example", gogen.Options{Package: "traces", ChoicePolicy: "longest"})
	hostRule := generate(t, "choices.host.prosa", "Example", gogen.Options{Package: "traces", ChoicePolicy: "longest", Bindings: bindings})
	for _, variant := range []struct {
		name    string
		parser  []byte
		setting string
	}{
		{"first", defaultParser, "false"},
		{"longest", longestParser, "true"},
	} {
		path := filepath.Join(dir, variant.name)
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(path, "parser.go"), variant.parser)
		write(t, filepath.Join(path, "host.go"), hostRule)
		write(t, filepath.Join(path, "policy_test.go"), []byte("package traces\nconst longest = "+variant.setting+"\n"))
		copyFile(t, "testdata/traces_test.go", filepath.Join(path, "traces_test.go"))
	}

	goTest := exec.Command("go", "test", "-mod=readonly", "-count=1", "./...")
	goTest.Dir = dir
	goTest.Env = append(os.Environ(), "GOWORK=off")
	if out, err := goTest.CombinedOutput(); err != nil {
		t.Fatalf("generated choice traces: %v\n%s", err, out)
	}
}

func generate(t *testing.T, source, selected string, options gogen.Options) []byte {
	t.Helper()
	grammar, err := fragments.Compile(source, fragments.Options{
		Selected: selected,
		External: options.Bindings.External(),
	})
	if err != nil {
		t.Fatal(err)
	}
	code, err := gogen.Generate(grammar, options)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func copyFile(t *testing.T, source, target string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	write(t, target, data)
}

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}
