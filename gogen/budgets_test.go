package gogen

import (
	"os"
	"testing"
)

func TestGeneratedBudgets(t *testing.T) {
	path := put(t, t.TempDir(), "budgets.prosa", `language Budgets
token Word = "é"+
token Unit = "x"
token Prefix = "a"
token Longer = "a" "b"+ "z"
token Filler = "b"
skip Space = " "+
root File = Word->word | Unit{32}
`)
	program := compile(t, path, "", nil)
	code := emit(t, program, Options{Package: "budgets", ChoicePolicy: "longest"})
	test, err := os.ReadFile("testdata/budgets/budgets_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	runGenerated(t, map[string]string{
		"budgets.go":      string(code),
		"budgets_test.go": string(test),
	})
}
