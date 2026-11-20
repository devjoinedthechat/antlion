VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build test check diagram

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

diagram:
	python3 scripts/diagram-svg.py
