# Learning log

For every phase: the Go and Kubernetes ideas used, explained simply, with
the file where you can see each one. Read the file next to the explanation.

## Phase 0 — scaffold

### Go module (`go.mod`)
A **module** is one versioned unit of Go code — like a Python package
with its `pyproject.toml`. `go.mod` names it and states the Go version:

- `module github.com/vladyslav-krutii/secscan-operator` — the import path
  prefix of every package in this repo.
- `go 1.27` — the language version the code is written for.
- `toolchain go1.27.4` — the exact compiler to use (like pinning a Docker
  base image by digest, but for the compiler).

Later `go.sum` appears: a hash of every dependency, like a lockfile with
checksums. If a dependency's code changes, the hash no longer matches and the
build fails — supply-chain protection for free.

Docs: <https://go.dev/doc/modules/gomod-ref>, <https://go.dev/doc/toolchain>

### Packages and directories
In Go **one directory = one package**. `internal/version/` is package
`version`; you import it by path:
`github.com/vladyslav-krutii/secscan-operator/internal/version`
(see `cmd/secscan/main.go`).

- `package main` + `func main()` = an executable (`cmd/secscan/main.go`).
- `internal/` is enforced by the compiler: only code inside this module can
  import it. `pkg/` is just a convention for "public, importable".

### Exported vs unexported
A name starting with a **capital letter** is exported (public):
`version.String`, `version.Version`. Lowercase = private to the package.
There are no `public`/`private` keywords. See `internal/version/version.go`.

### Build-time variables (`-ldflags -X`)
`internal/version/version.go` declares `var Version = "dev"`. The Makefile
`build` target overwrites it during linking:
`-X github.com/.../internal/version.Version=v0.1.0`. So the binary knows its
own version without a generated file. Only works for `string` variables.

### Tests: `_test.go` and table-driven tests
Files ending in `_test.go` are compiled only by `go test`. A test is
`func TestXxx(t *testing.T)`. `internal/version/version_test.go` shows the
idiomatic **table-driven test**: a slice of anonymous structs (cases), a loop,
and `t.Run(name, ...)` so each case is a named subtest
(`go test -run TestString/release ./internal/version`).
`t.Cleanup` restores the global variables after the test — like a pytest
fixture teardown.

Docs: <https://go.dev/wiki/TableDrivenTests>

### `strings.Cut` and error handling (`hack/help/main.go`)
`before, after, found := strings.Cut(s, ":")` — Go functions can return
several values. Errors are values too: `f, err := os.Open(...)` then
`if err != nil { ... }`. No exceptions. `defer f.Close()` runs when the
function returns — like a `with` block in Python.

### golangci-lint (`.golangci.yml`)
One tool that runs many linters. Highlights for this project:
`bodyclose` (forgot `resp.Body.Close()` → leaked connections), `noctx`
(HTTP request without a `context` → can't be cancelled), `errorlint`
(compare errors with `errors.Is`, not `==`), `gosec` (security smells).

### Interview questions
- *Why commit `go.sum`?* It pins the exact content (hash) of each dependency;
  builds are reproducible and a tampered module is rejected.
- *`internal/` vs `pkg/`?* `internal/` is enforced by the compiler;
  `pkg/` is only a naming convention for importable code.
- *How does a Go binary know its version?* `-ldflags "-X pkg.Var=value"` at
  link time.
