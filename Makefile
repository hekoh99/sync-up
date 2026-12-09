.DEFAULT_GOAL := help

GO ?= go
AIR ?= air
BINARY := bin/sync-up

.PHONY: help build run dev test clean

help:
	@echo "make build  Build the bot"
	@echo "make run    Run the bot"
	@echo "make dev    Run the bot with Air live reload"
	@echo "make test   Run Go tests"
	@echo "make clean  Remove build artifacts"

build:
	@mkdir -p bin
	$(GO) build -o $(BINARY) ./cmd/bot

run:
	$(GO) run ./cmd/bot

dev:
	@command -v $(AIR) >/dev/null 2>&1 || { echo "Air is not installed. Run: go install github.com/air-verse/air@latest"; exit 1; }
	$(AIR) -c .air.toml

test:
	$(GO) test ./...

clean:
	rm -rf bin tmp
