# secscan-operator — developer tasks.
#
# Recipes are plain commands (no shell tricks) so they run both in CI (Linux)
# and on Windows with GNU make. `make help` lists the targets.

MODULE  := github.com/vladyslav-krutii/secscan-operator
VERSION ?= $(shell git describe --tags --always --dirty)
COMMIT  ?= $(shell git rev-parse --short HEAD)

# -s -w strip debug symbols (smaller binary); -X stamps the version.
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT)

ifeq ($(OS),Windows_NT)
EXE := .exe
endif

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@go run ./hack/help Makefile

.PHONY: fmt
fmt: ## Format code (gofmt via golangci-lint formatters)
	golangci-lint fmt

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint (config: .golangci.yml)
	golangci-lint run

.PHONY: test
test: ## Run unit tests (CI adds -race, which needs cgo)
	go test ./... -coverprofile=cover.out

.PHONY: tidy
tidy: ## Tidy go.mod / go.sum
	go mod tidy

.PHONY: build
build: ## Build the secscan CLI into bin/
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/secscan$(EXE) ./cmd/secscan

.PHONY: verify
verify: vet lint test ## Everything CI runs
