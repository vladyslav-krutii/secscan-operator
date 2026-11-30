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

##@ Code generation (tools pinned in go.mod `tool` block, run with `go tool`)
# Package paths are explicit: controller-gen v0.23 does not expand "./..." on Windows.

# Kubernetes version of the kube-apiserver/etcd binaries envtest runs.
# Matches k8s.io/api v0.37 in go.mod.
ENVTEST_K8S_VERSION ?= 1.37.0
# Extra go test flags, e.g. make test TEST_FLAGS=-race (CI does this).
TEST_FLAGS ?=

.PHONY: manifests
manifests: ## Generate CRD and RBAC YAML (config/) from the +kubebuilder markers
	go tool controller-gen rbac:roleName=manager-role crd paths="./api/v1alpha1" paths="./internal/controller" output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: ## Generate DeepCopy methods (zz_generated.deepcopy.go)
	go tool controller-gen object:headerFile="hack/boilerplate.go.txt" paths="./api/v1alpha1"

.PHONY: setup-envtest
setup-envtest: ## Download kube-apiserver and etcd for envtest into bin/k8s
	go tool setup-envtest use $(ENVTEST_K8S_VERSION) --bin-dir bin

.PHONY: test
# Exported only for this target: envtest finds its binaries through it.
test: export KUBEBUILDER_ASSETS = $(abspath $(shell go tool setup-envtest use $(ENVTEST_K8S_VERSION) --bin-dir bin -p path))
test: setup-envtest ## Run unit and envtest tests (CI adds -race, which needs cgo)
	go test $(TEST_FLAGS) ./... -coverprofile=cover.out

##@ Monitoring

# promtool from the official Prometheus image, pinned by digest.
PROMETHEUS_IMAGE ?= prom/prometheus:v3.16.0@sha256:e04987641b57704f408e31f6373ba4138ecf27cb4a165d24aabb6c38fddd0f06

.PHONY: test-alerts
test-alerts: ## Check and unit-test the alerting rules with promtool (needs Docker)
	go run ./hack/promrules config/monitoring/prometheus-rules.yaml bin/alerts.rules.yaml
	docker run --rm -v "$(CURDIR):/work" -w /work --entrypoint promtool $(PROMETHEUS_IMAGE) check rules bin/alerts.rules.yaml
	docker run --rm -v "$(CURDIR):/work" -w /work --entrypoint promtool $(PROMETHEUS_IMAGE) test rules config/monitoring/tests/alerts_test.yaml

.PHONY: tidy
tidy: ## Tidy go.mod / go.sum
	go mod tidy

.PHONY: build
build: ## Build the secscan CLI into bin/
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/secscan$(EXE) ./cmd/secscan

.PHONY: verify
verify: vet lint test ## Everything CI runs
