BIN     := bin/go-safe-dataset
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build install test race vet fmt check clean

all: check build

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/go-safe-dataset

install:
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/go-safe-dataset

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

# Fails if the code is not gofmt-ed
check: vet test
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; echo "gofmt needed: make fmt"; exit 1)

clean:
	rm -rf bin
