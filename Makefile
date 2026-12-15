.PHONY: check fmt fmt-check vet test
check: fmt-check vet test
fmt:
	gofmt -w cmd examples fragments gogen lemonimport pegimport yaccimport
fmt-check:
	@test -z "$$(gofmt -l cmd examples fragments gogen lemonimport pegimport yaccimport)" || { gofmt -l cmd examples fragments gogen lemonimport pegimport yaccimport; exit 1; }
vet:
	go vet ./...
test:
	go test -race -count=1 ./...
