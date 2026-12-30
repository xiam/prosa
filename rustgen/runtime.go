package rustgen

import _ "embed"

//go:embed runtime.rs.txt
var runtimeSource string

// RuntimeSource returns the embedded zero-dependency Rust parser runtime source.
func RuntimeSource() string {
	return runtimeSource
}
