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
  missingHeaders: [permissions-policy]
```

It is the third part of one system:

| Repo | Role |
|---|---|
| [secscan](https://github.com/vladyslav-krutii/secscan) | FastAPI scanner API: grades headers A–F, SSRF protection, rate limit |
| **secscan-operator** (this repo) | `HeaderScan` CRD + controller + `secscan` CLI; calls SecScan **only through its public API** |
| [k8s-attack-defense-lab](https://github.com/vladyslav-krutii/k8s-attack-defense-lab) | kind cluster (Calico, PSA restricted, Kyverno, Falco, Prometheus + Grafana) where both run |

## The system

```mermaid
flowchart LR
    subgraph gh["GitHub"]
        opci["secscan-operator<br/>release.yml"]
        ssci["secscan<br/>ci.yml"]
    end
    ghcr[("GHCR<br/>signed images<br/>+ SBOMs")]
    opci -- "build, Cosign keyless (OIDC)" --> ghcr
    ssci -- "build, Cosign keyless (OIDC)" --> ghcr

    subgraph lab["k8s-attack-defense-lab: kind + Calico"]
        kyv{{"Kyverno: admit only images<br/>signed by the right workflow"}}
        user([user / Ingress owner]) -- "HeaderScan<br/>or Ingress annotation" --> apis[(K8s API)]
        subgraph opns["ns secscan-operator-system (PSA restricted)"]
            op["operator<br/>distroless, read-only"]
        end
        subgraph ssns["ns secscan (PSA restricted)"]
            ss["SecScan API<br/>SSRF guard, rate limit"]
        end
        subgraph mon["ns monitoring"]
            prom["Prometheus"] --> graf["Grafana<br/>dashboard + alerts"]
        end
        apis <-- "watch / status / Events" --> op
        op -- "GET /scan (only allowed egress)" --> ss
        prom -- "HTTPS /metrics + token<br/>(only allowed ingress)" --> op
        falco["Falco<br/>runtime detection"]
    end
    ghcr -- "pull by digest" --> kyv
    kyv -.-> op
    kyv -.-> ss
    ss -- "public targets only" --> web((Internet sites))
```

- The **operator** turns a URL in a custom resource into a grade in its
  status. It never contacts the scanned site itself: its egress policy
  allows only DNS, SecScan and the API server.
- **SecScan** does the scanning and owns the decision *what may be scanned*;
  a private target comes back as the operator's `BlockedByPolicy` condition.
- The **lab** supplies the guard rails around both: Calico enforces the
  NetworkPolicies, Kyverno checks every image's keyless signature against
  the exact workflow that may have signed it, Prometheus and Grafana show
  grades and fire alerts, Falco watches runtime behaviour.

> **Status: all 7 phases done.** Hardened, signed, tested in CI on the lab's
> cluster setup and live in the lab. See [Roadmap](#roadmap).

## The `HeaderScan` resource

| Field | Type | Validation (enforced by the API server, CEL/OpenAPI) |
|---|---|---|
| `spec.url` | string | absolute `http`/`https` URL with a host, no `user:pass@`, max 2048 chars |
| `spec.interval` | duration | `5m` – `168h`, default `1h` |
| `spec.minGrade` | `A`–`F` | default `B` |
| `status.grade`, `status.score` | | last result; `score` 0–100 |
| `status.missingHeaders` | []string | headers the target did not send |
| `status.lastScanTime`, `status.nextScanTime` | time | |
| `status.conditions` | | `Ready`, `Degraded`, `BlockedByPolicy` |

The CRD deliberately does **not** reject private or internal addresses:
SecScan's SSRF guard is the single place that decides what may be scanned,
and the operator reports its refusal as `BlockedByPolicy`.
`status` is a subresource, so permission to edit a `HeaderScan` does not
include permission to fake its grade.

### How the controller behaves

| Situation | Ready | Degraded | BlockedByPolicy | Next attempt |
|---|---|---|---|---|
| grade ≥ `minGrade` | True | False | False | after `interval` |
| grade < `minGrade` | False | True | False | after `interval` |
| SecScan's SSRF guard refused the target | False | False | **True** | **none** until the spec changes |
| target cannot be scanned (DNS, ...) | False | True | False | after `interval` |
| SecScan rate-limited / busy / down | **Unknown** | True | False | `max(Retry-After, 30s)`, capped at `interval` |

Each scan also emits a Kubernetes Event (`kubectl describe hs <name>`).
The operator uses one SecScan client for all HeaderScans, so its
client-side rate limiter (10/min) covers the whole operator. Flags:
`--secscan-url` (default `http://secscan.secscan.svc.cluster.local`),
`--secscan-rate-limit`, `--secscan-timeout`.

Example:

```text
$ kubectl get hs
NAME     URL                  GRADE   SCORE   MIN   READY   LAST SCAN   AGE
github   https://github.com   B       83      B     True    2m          1h
```

Install the CRD into a cluster: `kubectl apply -f config/crd/bases/`.

## Ingress auto-discovery

Annotate an Ingress and the operator creates one `HeaderScan` per host
([sample](config/samples/ingress_discovery.yaml)):

```yaml
metadata:
  annotations:
    secscan.dev/scan: "true"     # opt-in (exactly "true")
    secscan.dev/interval: "6h"   # optional
    secscan.dev/min-grade: "A"   # optional
```

- Hosts listed under `spec.tls` are scanned over `https`, others over
  `http`; wildcard hosts are skipped.
- The HeaderScans are owned by the Ingress (`ownerReferences`): deleting the
  Ingress deletes them; removing a host or the annotation deletes the
  matching ones.
- A HeaderScan the operator did not create is never overwritten or
  deleted, even if its name or labels collide.
- Bad annotation values are rejected by the CRD and reported as a
  `Warning` Event on the Ingress.
- Disable with `--enable-ingress-discovery=false`.

## Metrics, alerts, dashboard

The manager's `/metrics` (HTTPS, token + RBAC checked) exposes:

| Metric | Meaning |
|---|---|
| `secscan_operator_headerscan_grade` / `_min_grade` | grade and required minimum per HeaderScan (A=5 … F=1) |
| `secscan_operator_headerscan_score` | score 0–100 |
| `secscan_operator_headerscan_blocked` | 1 if SecScan's SSRF guard refused the target |
| `secscan_operator_headerscan_last_scan_timestamp_seconds`, `_interval_seconds` | for staleness |
| `secscan_operator_scans_total{result}` | success, below_min, blocked, invalid, rate_limited, unavailable, failed |
| `secscan_operator_scan_duration_seconds` | latency of the SecScan call (histogram) |

Alerts ([`config/monitoring/prometheus-rules.yaml`](config/monitoring/prometheus-rules.yaml)),
each covered by `promtool` unit tests (`make test-alerts`, also in CI):
`SecScanGradeBelowMinimum`, `SecScanTargetBlocked`, `SecScanScanStale`,
`SecScanScansFailing`.

With the lab's Prometheus + Grafana (`make monitoring` in
[k8s-attack-defense-lab](https://github.com/vladyslav-krutii/k8s-attack-defense-lab)):

```sh
kubectl apply -k config/monitoring   # ServiceMonitor, PrometheusRule, RBAC, dashboard ConfigMap
```

The dashboard ([JSON](config/monitoring/dashboards/secscan-operator.json))
shows every target's grade, minimum, score and last scan, plus scan results,
latency and firing alerts; Grafana's sidecar loads it into the *SecScan* folder.

## Deploy and security

```sh
make deploy-lab   # from WSL/Linux: Kyverno policy first, then the signed image, then monitoring
```

- **Signed releases.** A `v*` tag runs `release.yml`: GoReleaser builds the
  image (amd64+arm64) and CLI archives with Syft SBOMs; Cosign signs them
  keyless with the workflow's GitHub OIDC identity. In the lab, a Kyverno
  `NamespacedImageValidatingPolicy` admits only images signed by **this
  repo's `release.yml` on a version tag**, by digest - an unsigned image,
  or one signed by any other workflow or repo, is denied.
- **Pod:** distroless nonroot, read-only root FS, no capabilities, PSA
  `restricted`.
- **Network:** default deny; egress only DNS, SecScan and the API server;
  `/metrics` only from Prometheus.
- **RBAC:** every verb explained in [docs/RBAC.md](docs/RBAC.md).
- **CI gates:** gitleaks, govulncheck, gosec, Trivy (fs, rendered manifests,
  image), e2e on kind with SecScan.

Evidence (live in the lab vs CI) is in [docs/SECURITY.md](docs/SECURITY.md).

```sh
cosign verify ghcr.io/vladyslav-krutii/secscan-operator:<version> \
  --certificate-identity-regexp '^https://github\.com/vladyslav-krutii/secscan-operator/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## CLI: `secscan scan`

```sh
# signed archives on the Releases page, or:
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

Requires Go 1.27 (the exact toolchain is pinned in `go.mod`), GNU make and
[golangci-lint](https://golangci-lint.run) v2.

```sh
make help                # list targets
make verify              # vet + lint + test (unit + envtest)
make generate manifests  # regenerate DeepCopy, CRD and RBAC after editing api/
make build               # bin/secscan
docker build -t secscan-operator:dev .
```

Code generators (`controller-gen`, `setup-envtest`) are pinned in the
`tool` block of `go.mod` and run with `go tool`; nothing to install globally.
`make test` downloads kube-apiserver and etcd for [envtest](https://book.kubebuilder.io/reference/envtest)
into `bin/k8s` on first run.

## Roadmap

| Phase | Content | Status |
|---|---|---|
| 0 | Scaffold: Go module, Makefile, golangci-lint, CI | done |
| 1 | `pkg/secscan` API client + `secscan scan` CLI (CI gate) | done |
| 2 | `HeaderScan` CRD (kubebuilder, CEL validation) | done |
| 3 | Controller: status, conditions, events, requeue | done |
| 4 | Ingress auto-discovery | done |
| 5 | Prometheus metrics, Grafana dashboard, alerts | done |
| 6 | Least-privilege RBAC, hardened image, supply chain, e2e on kind | done |
| 7 | Docs: diagram, threat model, interview notes | done |

## Docs

- [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) — STRIDE per trust boundary: the operator as a privileged component
- [docs/INTERVIEW.md](docs/INTERVIEW.md) — project story, hardest findings, Q&A, demo script (Ukrainian)
- [docs/SECURITY.md](docs/SECURITY.md) — deployment, network, supply chain; live evidence
- [docs/RBAC.md](docs/RBAC.md) — every permission and why
- [docs/DECISIONS.md](docs/DECISIONS.md) — every design decision and why (Ukrainian)
- [docs/LEARNING.md](docs/LEARNING.md) — Go and Kubernetes concepts, phase by phase (Ukrainian)

## License

[MIT](LICENSE)
