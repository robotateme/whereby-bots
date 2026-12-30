.DEFAULT_GOAL := build

GO ?= go
NODE ?= node
CONFIG ?= config.yaml
VIDEO_DIR ?= video-examples
VIDEO_PROFILE ?= standard

.PHONY: build setup-browser run webcam test vet check fmt

build:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -buildvcs=false -ldflags="-s -w" -o bot .

setup-browser:
	sh setup-browser.sh

run: export BOT_CONFIG = $(CONFIG)
run: build
	./bot -config "$$BOT_CONFIG"

webcam: export WEBCAM_VIDEO_DIR = $(VIDEO_DIR)
webcam: export WEBCAM_VIDEO_PROFILE = $(VIDEO_PROFILE)
webcam:
	sh compress-webcam.sh "$$WEBCAM_VIDEO_DIR" "$$WEBCAM_VIDEO_PROFILE"

test:
	$(GO) test ./...
	$(NODE) dom.test.cjs

vet:
	$(GO) vet ./...

check: test vet

fmt:
	$(GO) fmt ./...
