SHELL := /bin/sh

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
LDFLAGS := -s -w -X main.version=$(VERSION) -X uplink/internal/check.Version=$(VERSION)
BIN := bin/uplink

.PHONY: all build install test vet fmt fmt-check clean run snapshot cross

all: build

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/uplink

install:
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/uplink

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

fmt-check:
	@out="$$(gofmt -l cmd internal)"; \
	if [ -n "$$out" ]; then echo "files need gofmt:"; echo "$$out"; exit 1; fi

clean:
	rm -rf bin dist

run:
	go run ./cmd/uplink

snapshot:
	goreleaser release --snapshot --clean

cross:
	@mkdir -p bin
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/uplink-windows-amd64.exe ./cmd/uplink
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/uplink-darwin-arm64 ./cmd/uplink
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/uplink-linux-amd64 ./cmd/uplink
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/uplink-linux-arm64 ./cmd/uplink
