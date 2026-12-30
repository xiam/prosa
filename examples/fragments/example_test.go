package fragments_test

import (
	"fmt"
	"github.com/xiam/prosa/fragments"
)

func ExampleCompileFragment() {
	standalone, err := fragments.Link("counts.prosa", nil)
	if err != nil {
		panic(err)
	}

	selected, err := fragments.CompileFragment("count.prosa", "Count", nil)
	if err != nil {
		panic(err)
	}

	count, _ := standalone.Lookup(selected.Selected.ID)
	fmt.Println(count.Name, selected.Selected.Name)

	left := standalone.Files[0].Imports[0].Target
	right := standalone.Files[0].Imports[1].Target
	fmt.Println(left.Imports[0].Target == right.Imports[0].Target)
	// Output:
	// Count Count
	// true
}
