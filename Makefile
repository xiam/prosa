.PHONY: check check-rust fmt fmt-check vet test
check: fmt-check vet test
check-rust:
	@command -v rustc >/dev/null 2>&1 || { echo "rustc is required for check-rust" >&2; exit 1; }
	PROSA_REQUIRE_RUSTC=1 go test -race -count=1 ./cmd/prosa ./rustgen/... ./internal/recognitionoracle/...
fmt:
	gofmt -w cmd examples fragments gogen lemonimport pegimport rustgen scannerdfa yaccimport
fmt-check:
	@test -z "$$(gofmt -l cmd examples fragments gogen lemonimport pegimport rustgen scannerdfa yaccimport)" || { gofmt -l cmd examples fragments gogen lemonimport pegimport rustgen scannerdfa yaccimport; exit 1; }
vet:
	go vet ./...
test:
	go test -race -count=1 ./...
