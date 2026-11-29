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

> **Status: Phase 0 — scaffold.** See [Roadmap](#roadmap).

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
| 1 | `pkg/secscan` API client + `secscan scan` CLI (CI gate) | |
| 2 | `HeaderScan` CRD (kubebuilder, CEL validation) | |
| 3 | Controller: status, conditions, events, requeue | |
| 4 | Ingress auto-discovery | |
| 5 | Prometheus metrics, Grafana dashboard, alerts | |
| 6 | Least-privilege RBAC, hardened image, supply chain, e2e on kind | |
| 7 | Docs: diagram, threat model, interview notes | |

## Docs

- [docs/DECISIONS.md](docs/DECISIONS.md) — every design decision and why
- [docs/LEARNING.md](docs/LEARNING.md) — Go and Kubernetes concepts, phase by phase

## License

[MIT](LICENSE)
