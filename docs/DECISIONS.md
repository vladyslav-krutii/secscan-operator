# Decisions

Short records: what was decided, why, and what was rejected. Newest phase
at the bottom. A decision can be superseded later; then it is marked, not
deleted.

## Phase 0 — scaffold

### D0.1 Go 1.27, exact toolchain pinned in `go.mod`
`go 1.27` is the language version; `toolchain go1.27.4` pins the exact
compiler. CI reads it via `setup-go` `go-version-file: go.mod`, so local
builds and CI use the same compiler. A newer local Go downloads 1.27.4
automatically (`GOTOOLCHAIN=auto`, the default).

### D0.2 Module path = GitHub path
`github.com/vladyslav-krutii/secscan-operator`, so `go install
github.com/vladyslav-krutii/secscan-operator/cmd/secscan@latest` works.

### D0.3 Layout
- `cmd/secscan` — the CLI binary (Phase 1). The operator binary will be
  `cmd/main.go` as kubebuilder generates it (Phase 2).
- `pkg/secscan` — the API client, **public** (`pkg/`) because other tools may
  import it.
- `internal/` — code no other module may import (version info now).
- `hack/` — dev helper programs (kubebuilder convention).

### D0.4 Hand-written scaffold now, kubebuilder in Phase 2
`kubebuilder init` refuses to run in a directory with existing Go code, and
Phase 1 (client + CLI) does not need it. In Phase 2 kubebuilder is run in a
temporary directory and its files (`cmd/main.go`, `config/`, `api/`,
`internal/controller/`, Makefile targets) are merged in, so the generated
code is still recognisable as standard kubebuilder layout.

### D0.5 Makefile works on Windows too
I develop on Windows (PowerShell), CI runs on Linux. Recipes are plain
commands without `grep`/`awk`/`2>/dev/null`; `make help` is a small Go
program (`hack/help`) instead of the usual awk one-liner.

### D0.6 golangci-lint v2 with a focused linter set
`standard` set plus linters that catch real bugs in this kind of code:
`bodyclose`, `noctx` (HTTP client), `errorlint`, `gosec`. Version pinned
(`v2.15.0`) in CI. Rejected: `enable-all` — noisy, and new linters in a
release would break the build without a code change.

### D0.7 Minimal CI from day one
`test` (tidy check, vet, `-race` tests, build) and `lint`. Actions pinned by
commit SHA (same SHAs as SecScan where the action is shared), top-level
`permissions: contents: read`, `persist-credentials: false` on checkout.
Security scanners (gosec standalone, govulncheck, Trivy, Gitleaks),
goreleaser and e2e come in Phase 6.
