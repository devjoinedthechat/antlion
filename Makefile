VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build test check vulncheck diagram

build:
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/antlion ./cmd/antlion

test:
	go test -race -count=1 ./...
	cd sdk/python && python3 -m unittest discover -s tests
	cd sdk/typescript && npm test

# Everything CI runs. Chain a push on this target's exit code.
check:
	sh scripts/gofmt-check.sh
	go vet ./...
	$(MAKE) test

# Known vulnerabilities in the Go version and the modules. Needs a network.
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

diagram:
	python3 scripts/diagram-svg.py
