# secscan-operator

A Kubernetes operator that grades the HTTP security headers of your URLs,
continuously, as a custom resource:

```yaml
apiVersion: secscan.dev/v1alpha1
kind: HeaderScan
metadata:
  name: github
spec:
  url: https://github.com
  interval: 1h
  minGrade: B
status:            # filled in by the operator
  grade: B
  score: 83
  missingHeaders: [content-security-policy]
```

It is the third part of one system:

| Repo | Role |
|---|---|
| [secscan](https://github.com/vladyslav-krutii/secscan) | FastAPI scanner API: grades headers A–F, SSRF protection, rate limit |
| **secscan-operator** (this repo) | `HeaderScan` CRD + controller + `secscan` CLI; calls SecScan **only through its public API** |
| [k8s-attack-defense-lab](https://github.com/vladyslav-krutii/k8s-attack-defense-lab) | kind cluster (Calico, PSA restricted, Kyverno, Falco, Grafana) where both run |

> **Status: Phase 1 — API client and CLI.** See [Roadmap](#roadmap).

## CLI: `secscan scan`

```sh
go install github.com/vladyslav-krutii/secscan-operator/cmd/secscan@latest
export SECSCAN_API_URL=http://localhost:8000   # or --api

secscan scan https://github.com
secscan scan https://github.com -o json
secscan scan https://github.com -o sarif > secscan.sarif
secscan scan https://github.com --fail-below B      # CI gate
```

```text
URL:    https://github.com
Grade:  B (83/100)

HEADER                     STATUS   POINTS  NOTES
strict-transport-security  present  25
content-security-policy    present  18      CSP allows 'unsafe-inline': inline scripts can run (XSS).
x-frame-options            present  15
x-content-type-options     present  15
referrer-policy            present  10
permissions-policy         MISSING  0       Add Permissions-Policy to gate browser APIs.
```

| Exit code | Meaning |
|---|---|
| 0 | scan done, grade at or above `--fail-below` |
| 1 | grade below `--fail-below` |
| 2 | usage error (bad flag, URL missing) |
| 3 | target **blocked by SecScan policy** (SSRF guard: private IP, port, scheme) |
| 4 | scan failed (SecScan unreachable, target timeout, ...) |

The client ([`pkg/secscan`](pkg/secscan)) stays under SecScan's rate limit
(10/min, token bucket) and retries 429/503/504 with exponential backoff and
jitter, honouring `Retry-After`. Blocked targets are never retried.

As a CI gate (GitHub Actions, SecScan as a service container):

```yaml
- run: go install github.com/vladyslav-krutii/secscan-operator/cmd/secscan@<tag>
- run: secscan scan https://staging.example.com --fail-below B -o sarif > secscan.sarif
  env:
    SECSCAN_API_URL: http://localhost:8000
```

## Quick start (developer)

Requires Go 1.27 (the exact toolchain is pinned in `go.mod`) and
[golangci-lint](https://golangci-lint.run) v2.

```sh
make help     # list targets
make verify   # vet + lint + test
make build    # bin/secscan
```

## Roadmap

| Phase | Content | Status |
|---|---|---|
| 0 | Scaffold: Go module, Makefile, golangci-lint, CI | done |
| 1 | `pkg/secscan` API client + `secscan scan` CLI (CI gate) | done |
| 2 | `HeaderScan` CRD (kubebuilder, CEL validation) | |
| 3 | Controller: status, conditions, events, requeue | |
| 4 | Ingress auto-discovery | |
| 5 | Prometheus metrics, Grafana dashboard, alerts | |
| 6 | Least-privilege RBAC, hardened image, supply chain, e2e on kind | |
| 7 | Docs: diagram, threat model, interview notes | |

## Docs

- [docs/DECISIONS.md](docs/DECISIONS.md) — every design decision and why (Ukrainian)
- [docs/LEARNING.md](docs/LEARNING.md) — Go and Kubernetes concepts, phase by phase (Ukrainian)

## License

[MIT](LICENSE)
