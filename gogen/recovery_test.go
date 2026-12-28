package gogen

import (
	"os"
	"testing"
)

func TestGeneratedRecovery(t *testing.T) {
	path := put(t, t.TempDir(), "records.prosa", `language Records
token Word = [\p{L}]+
token Equals = "="
token Separator = ";"
token Wrong = "?"
skip Space = " "+
node Record = Word->key Equals Word->value
node Optional = Word->key Equals (Word->value)?
node Duplicate = Word->key Equals Word->value Word->value
node NullablePrefix = (Word->key)? Equals? Word->value
node Composite = Word->key Equals (Word | Wrong)->value
node Choice = Word->key (Equals Word->value | Separator Word)
node Child = Word->leaf
node NodeCapture = Word->key Equals Child->value
node Repeated = Word->key Equals (Word->value)+
node Lone = Word->value
node Detail = Word->key Equals Word->value Separator Word->tail
root File = Record->records (Separator Record->records)* | "@" Wrong (Optional | Duplicate | NullablePrefix | Composite | Choice | NodeCapture | Repeated | Lone) | "%" Detail->detail
`)
	program := compile(t, path, "", nil)
	code := emit(t, program, Options{Package: "records"})
	entry := emit(t, program, Options{Package: "entry", EntryRule: "Record"})
	speculativePath := put(t, t.TempDir(), "alternative.prosa", `language Choice
token Word = [\p{L}]+
token Equals = "="
node Record = Word->key Equals Word->value
root File = Record->rejected | Word->accepted Equals
`)
	speculative := emit(t, compile(t, speculativePath, "", nil), Options{Package: "alternative", ChoicePolicy: "longest"})
	emptyPath := put(t, t.TempDir(), "empty.prosa", `language Empty
root File = File{0}
`)
	empty := emit(t, compile(t, emptyPath, "", nil), Options{Package: "empty"})
	test, err := os.ReadFile("testdata/recovery/records_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	runGenerated(t, map[string]string{
		"records.go":            string(code),
		"records_test.go":       string(test),
		"entry/entry.go":        string(entry),
		"alternative/parser.go": string(speculative),
		"empty/parser.go":       string(empty),
	})
}
