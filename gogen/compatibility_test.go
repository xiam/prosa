package gogen_test

import (
	"github.com/xiam/prosa/gogen"
	"testing"
)

func TestLegacyFieldSourceCompatibility(t *testing.T) {
	legacy := gogen.Field{"Number", "required"}
	if legacy != (gogen.Field{Operand: "Number", Shape: "required"}) {
		t.Fatal(legacy)
	}
}
