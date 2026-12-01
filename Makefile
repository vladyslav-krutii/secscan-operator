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

##@ Deploy (lab, from WSL/Linux)

IMAGE ?= ghcr.io/vladyslav-krutii/secscan-operator

.PHONY: deploy-lab
deploy-lab: ## Policy first, then the signed operator image, then monitoring
	bash hack/deploy-lab.sh

.PHONY: pin
pin: ## Pin config/overlays/lab to the digest of a release: make pin TAG=0.1.0
	bash hack/pin.sh $(IMAGE) $(TAG)

##@ Security scans (the CI "security" job runs these)

GOSEC_VERSION       ?= v2.30.0
GOVULNCHECK_VERSION ?= v1.10.0

.PHONY: security
security: secrets vulncheck gosec trivy-fs trivy-config ## All security scans

.PHONY: secrets
secrets: ## gitleaks over the whole git history
	gitleaks git --no-banner --redact .

.PHONY: vulncheck
vulncheck: ## govulncheck: known vulnerabilities in code paths we actually call
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: gosec
gosec: ## gosec static security analysis (writes gosec.sarif for GitHub code scanning)
	go run github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION) -exclude-generated -fmt sarif -out gosec.sarif -stdout -verbose text ./...

.PHONY: trivy-fs
trivy-fs: ## trivy: vulnerable dependencies and secrets in the repository
	trivy fs --scanners vuln,secret --severity HIGH,CRITICAL --exit-code 1 --skip-dirs bin --skip-dirs dist .

.PHONY: trivy-config
trivy-config: ## trivy: misconfigurations in the RENDERED manifests (overlays) and Dockerfiles
	kubectl kustomize config/overlays/lab -o bin/rendered-lab.yaml
	trivy config --severity MEDIUM,HIGH,CRITICAL --exit-code 1 --ignorefile .trivyignore.yaml bin/rendered-lab.yaml
	trivy config --severity MEDIUM,HIGH,CRITICAL --exit-code 1 --ignorefile .trivyignore.yaml --skip-dirs bin --skip-dirs config --skip-dirs dist .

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
