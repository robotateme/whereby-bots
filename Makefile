.DEFAULT_GOAL := build

GO ?= go
NODE ?= node
CONFIG ?= config.yaml
VIDEO_DIR ?= video-examples
VIDEO_PROFILE ?= standard

.PHONY: help build setup-browser run run-light webcam test vet check fmt

help:
	@printf '%s\n' \
		'Команды Makefile' \
		'  make help                            Показать справку' \
		'  make build                           Собрать bot для Linux x86-64 (цель по умолчанию)' \
		'  make setup-browser                   Установить Chrome for Testing' \
		'  make run CONFIG=config.local.yaml    Собрать и запустить ботов с указанным конфигом' \
		'  make run-light                       Запустить ботов в облегчённом режиме' \
		'  make webcam VIDEO_PROFILE=light      Сжать копии MP4 для виртуальной камеры' \
		'  make test                            Запустить тесты Go и DOM' \
		'  make vet                             Запустить go vet' \
		'  make check                           Запустить тесты и go vet' \
		'  make fmt                             Отформатировать Go-код' \
		'' \
		'Параметры и их значения по умолчанию' \
		'  CONFIG=config.yaml                   YAML-конфиг для make run и make run-light' \
		'  VIDEO_DIR=video-examples             Каталог исходников для make webcam' \
		'  VIDEO_PROFILE=standard               Профиль make webcam (standard или light)' \
		'  GO=go                                Команда Go' \
		'  NODE=node                            Команда Node.js'

build:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -buildvcs=false -ldflags="-s -w" -o bot .

setup-browser:
	sh setup-browser.sh

run run-light: export BOT_CONFIG = $(CONFIG)
run run-light: build

run:
	./bot -config "$$BOT_CONFIG"

run-light:
	./bot -config "$$BOT_CONFIG" -profile light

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
