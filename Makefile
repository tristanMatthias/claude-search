BIN := build/cs
PREFIX ?= $(HOME)/.local/bin

.PHONY: all build test vet fmt install clean

all: build

build:
	go build -o $(BIN) .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

install: build
	install -m 0755 $(BIN) $(PREFIX)/claude-search
	ln -sf $(PREFIX)/claude-search $(PREFIX)/cs

clean:
	rm -rf build
