.DEFAULT_GOAL := build

GO ?= go
NODE ?= node
CONFIG ?= config.yaml
WATCHER_CONFIG ?= config.watcher.yaml
VIDEO_DIR ?= video-examples
VIDEO_PROFILE ?= standard

.PHONY: help build setup-browser run run-light run-watcher ui-init ui-run webcam test vet check fmt

help:
	@printf '%s\n' \
		'Команды Makefile' \
		'  make help                            Показать справку' \
		'  make build                           Собрать bot для Linux x86-64 (цель по умолчанию)' \
		'  make setup-browser                   Установить Chrome for Testing' \
		'  make run CONFIG=config.local.yaml    Собрать и запустить ботов с указанным конфигом' \
		'  make run-light                       Запустить ботов в облегчённом режиме' \
		'  make run-watcher                     Запустить наблюдателя и затем основных ботов' \
		'  make ui-init                         Создать Linux runner Flutter-приложения' \
		'  make ui-run                          Запустить Flutter-панель управления' \
		'  make webcam VIDEO_PROFILE=light      Сжать копии MP4 для виртуальной камеры' \
		'  make test                            Запустить тесты Go и DOM' \
		'  make vet                             Запустить go vet' \
		'  make check                           Запустить тесты и go vet' \
		'  make fmt                             Отформатировать Go-код' \
		'' \
		'Параметры и их значения по умолчанию' \
		'  CONFIG=config.yaml                   YAML-конфиг для make run и make run-light' \
		'  WATCHER_CONFIG=config.watcher.yaml   Конфиг для make run-watcher' \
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

run-watcher: export BOT_CONFIG = $(WATCHER_CONFIG)
run-watcher: build
	@if [ ! -f "$$BOT_CONFIG" ]; then \
		cp config.watcher.example.yaml "$$BOT_CONFIG"; \
		printf 'Создан %s из шаблона. Укажите адрес комнаты и запустите make run-watcher повторно.\n' "$$BOT_CONFIG"; \
		exit 2; \
	fi
	./bot -config "$$BOT_CONFIG"

ui-init:
	sh ui/init-linux.sh

ui-run:
	cd ui && flutter pub get
	cd ui && flutter run -d linux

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
