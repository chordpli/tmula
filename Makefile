# tmula: every command there is. "make help" lists them.
SHELL := /bin/bash
BINARY := bin/tmula
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build run demo test lint fmt web dev shop ticketing clean help

## build: the single binary. The built console is committed, so this needs Go only.
build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BINARY) ./server/cmd/tmula

## run: build it and open the console in the browser.
run: build
	$(BINARY)

## demo: build it and try everything on a small shop with planted faults.
demo: build
	$(BINARY) demo

## test: the Go tests.
test:
	go test ./...

## lint: vet, and fail if a Go file is not formatted.
lint:
	go vet ./...
	@unformatted="$$(gofmt -l server)"; \
	if [ -n "$$unformatted" ]; then echo "gofmt needed on:"; echo "$$unformatted"; exit 1; fi

## fmt: format the Go files.
fmt:
	gofmt -w server

## web: after a change in web/, test and rebuild the console. Needs Node; commit what it writes.
web:
	cd web && npm ci && npm test && npm run build
	$(MAKE) build

## dev: the console with hot reload. It talks to an engine on :8080 (make run in another terminal).
dev:
	cd web && npm install && npm run dev

## shop: only the sample shop, on localhost:9000 (or SAMPLE_API_ADDR=host:port).
shop:
	go run ./server/examples/sample-api

## ticketing: only the sample ticket office, on localhost:9100 (or TICKETING_API_ADDR=host:port).
ticketing:
	go run ./server/examples/ticketing-api

clean:
	rm -rf bin

help:
	@sed -n 's/^## /  make /p' $(MAKEFILE_LIST)
