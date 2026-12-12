BIN     := build/cs
PREFIX  ?= $(HOME)/.local/bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build test fuzz cover lint vuln fmt tidy check install clean

all: build

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test:
	go test -race ./...

fuzz:
	go test -run='^$$' -fuzz=FuzzFastType -fuzztime=30s .
	go test -run='^$$' -fuzz=FuzzParseArgs -fuzztime=30s .
	go test -run='^$$' -fuzz=FuzzFTSQuery -fuzztime=30s .

cover:
	go test -coverpkg=./... -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

lint:
	golangci-lint run ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

fmt:
	golangci-lint fmt ./...

tidy:
	go mod tidy

# Everything CI runs.
check: tidy lint test vuln

install: build
	install -m 0755 $(BIN) $(PREFIX)/claude-search
	ln -sf $(PREFIX)/claude-search $(PREFIX)/cs

clean:
	rm -rf build coverage.out
