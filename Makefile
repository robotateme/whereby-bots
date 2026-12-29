.DEFAULT_GOAL := build

GO ?= go
NODE ?= node
CONFIG ?= config.yaml

.PHONY: build setup-browser run test vet check fmt

build:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -buildvcs=false -o bot .

setup-browser:
	sh setup-browser.sh

run: export BOT_CONFIG = $(CONFIG)
run: build
	./bot -config "$$BOT_CONFIG"

test:
	$(GO) test ./...
	$(NODE) dom.test.cjs

vet:
	$(GO) vet ./...

check: test vet

fmt:
	$(GO) fmt ./...
