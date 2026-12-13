#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
mkdir -p build/calls
go run ./cmd/prosa generate-go -in examples/calls/call.prosa -select FunctionCall -bindings examples/calls/call.bindings.json -package main -out build/calls/rules.go
cp examples/calls/main.go build/calls/main.go
go run -tags calls_example ./build/calls "$@"
