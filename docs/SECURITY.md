# Security: deployment, network, supply chain

How the operator is locked down, and the evidence for each claim. Live
results are from the kind lab cluster
([k8s-attack-defense-lab](https://github.com/vladyslav-krutii/k8s-attack-defense-lab):
Calico, Kyverno 1.20, Falco, kube-prometheus-stack) on 2026-12-01.

## Layers

| Layer | What | Where |
|---|---|---|
| Admission: PSA | namespace `restricted`, `enforce-version: v1.36` | `config/namespace/` |
| Admission: Kyverno | only images signed keyless by **this repo's `release.yml` on a `v*` tag**, by digest, for every image in the namespace | `config/policy/` (applied before the workload) |
| Pod | distroless `static:nonroot` (UID 65532), read-only root FS, no privilege escalation, drop `ALL`, seccomp `RuntimeDefault`, requests/limits | `config/manager/manager.yaml`, `Dockerfile*` |
| Identity | own ServiceAccount, least-privilege RBAC, every verb explained | [RBAC.md](RBAC.md) |
| Network | default deny both ways; ingress only Prometheus (monitoring) → `:8443`; egress only kube-dns, SecScan pods `:8000`, API server endpoint `:6443` | `config/network-policy/` |
| Metrics | HTTPS, bearer token checked (TokenReview + SubjectAccessReview), HTTP/2 off | `cmd/main.go` |
| Supply chain | pinned Go toolchain, `go.sum`, actions by SHA, base images by digest, CI tools by SHA-256; scanners as gates; SBOMs; Cosign keyless | `.github/workflows/`, `.goreleaser.yaml` |

The operator never contacts the scanned sites itself: SecScan does. Its
egress policy has no internet route at all, so a hostile `HeaderScan` cannot
make the operator an SSRF proxy, and a private target is refused by
SecScan's own guard (`BlockedByPolicy`).

## Network, checked live from inside the operator pod

An ephemeral debug container shares the pod's network namespace, so the
same NetworkPolicies apply (`kubectl debug --profile=restricted`):

```
OPEN     DNS lookup (kube-dns:53)
OPEN     SecScan Service :80 -> pod :8000
OPEN     API server (kubernetes.default:443)
BLOCKED  internet: example.com:443
BLOCKED  Grafana pod (monitoring:3000)
BLOCKED  cloud metadata 169.254.169.254:80

Ingress to /metrics (:8443):
from namespace phase6:          BLOCKED
from Prometheus (monitoring):   target "health":"up", lastError ""
```

SecScan's side is a separate, opt-in NetworkPolicy in the SecScan repo
(`k8s/components/operator-access`): only the operator's controller pods may
reach port 8000.

## Supply chain

```
git tag v* ──► release.yml (GitHub Actions, OIDC token)
                 ├─ GoReleaser: manager image (amd64+arm64) + SBOM attestation
                 │              CLI archives + Syft SPDX SBOMs + checksums.txt
                 ├─ cosign sign (keyless): Fulcio cert for
                 │     https://github.com/vladyslav-krutii/secscan-operator/.github/workflows/release.yml@refs/tags/v…
                 │     recorded in Rekor
                 └─ cosign verify with that exact identity, before finishing
Kyverno (lab) ──► admits a pod only if every image verifies against that identity
```

Signing is keyless: there is no private key to steal or rotate. What is
trusted is *who* signed (the workflow file and ref in the certificate) and
*who vouched* (GitHub's OIDC issuer), with the Rekor transparency log as a
public record.

### Admission, checked live

`kubectl run --dry-run=server` in `secscan-operator-system` (the webhooks
run, nothing is created), pods with a `restricted` securityContext so the
decision is Kyverno's, not PSA's:

| Image | Result | Kyverno's reason |
|---|---|---|
| `ghcr.io/vladyslav-krutii/secscan-operator@sha256:f756d0…` (**v0.1.0**, release.yml; first shown with v0.1.0-rc.1 `fae8ff…`) | **ADMITTED** | `pod/… created (server dry run)`; the lab's Deployment runs this digest |
| `docker.io/library/secscan-operator:dev` (same code, built locally) | **DENIED** | `image … does not have a digest` |
| `docker.io/library/busybox@sha256:a7dbc3…` (unsigned) | **DENIED** | `image is not signed by github.com/vladyslav-krutii/secscan-operator (.github/workflows/release.yml on a v* tag)` |
| `ghcr.io/vladyslav-krutii/secscan@sha256:91d9f1…` (signed by **SecScan's** CI) | **DENIED** | `expected SAN value to match regex "^https://github\.com/vladyslav-krutii/secscan-operator/…release\.yml@refs/tags/v…", got "https://github.com/vladyslav-krutii/secscan/.github/workflows/ci.yml@refs/heads/main"` |

The last row is the important one: being signed is not enough, it must be
signed by the right workflow of the right repository.

## CI gates

| Job | Checks | Fails on |
|---|---|---|
| `test` | tidy, generated code up to date, vet, unit + envtest (`-race`), promtool alert tests | any failure |
| `lint` | golangci-lint (incl. gosec, bodyclose, noctx, errorlint), `goreleaser check` | any finding |
| `security` | gitleaks (whole history), govulncheck, gosec (SARIF → code scanning), trivy fs (vuln + secret), trivy config on the **rendered** lab overlay and Dockerfiles | any finding not accepted in `.trivyignore.yaml` / `#nosec` with a reason |
| `image` | build, non-root user, trivy image | fixable HIGH/CRITICAL |
| `e2e` | kind + SecScan (signed image, pinned commit of its repo) + operator; public URL graded, private IP `BlockedByPolicy`, Ingress discovery + GC | any check |
| `Release` (tags) | GoReleaser, Cosign keyless, `cosign verify` of image and checksums | verification failure |

Accepted findings, each with a reason: `.trivyignore.yaml` (KSV-0125:
ghcr.io is "untrusted" for Trivy; trust here is the signature) and `#nosec`
annotations on dev tools in `hack/` and one validated `int32` conversion.

When Phase 6 started, govulncheck found **8 vulnerabilities in code paths
we call**, all in transitive modules (x/net, OpenTelemetry, gRPC). They
were fixed by raising those modules; govulncheck now reports 0 reachable.

## Verified live vs in CI

CI's `e2e` job builds the cluster the way the lab does (`make cluster
kyverno` from the lab repo at a pinned commit: kind + **Calico** +
**Kyverno**), so NetworkPolicy and admission are checked on every push
too, by the same scripts used in the lab (`hack/e2e*.sh`).

| Claim | Live (lab) | CI (`e2e` on kind + Calico + Kyverno) |
|---|---|---|
| Pod runs non-root, read-only FS, PSA restricted admits it | ✔ running pod | ✔ pod starts in a `restricted` namespace; image user check; trivy config |
| RBAC is exactly as documented (can / cannot) | ✔ `kubectl auth can-i` | ✔ indirectly: the operator works with it; no can-i matrix |
| Leader election works with trimmed RBAC | ✔ "Successfully acquired lease" | ✔ pod becomes ready |
| Egress only DNS / SecScan / API server | ✔ `hack/e2e-network.sh` | ✔ `hack/e2e-network.sh` |
| `/metrics` only from Prometheus pods in `monitoring` | ✔ (+ real Prometheus target up) | ✔ (a pod labelled like Prometheus; no Prometheus stack in CI) |
| Prometheus scrapes, dashboard has data, alerts fire | ✔ target up, Grafana queries, `SecScanGradeBelowMinimum` / `SecScanTargetBlocked` firing | ✔ promtool rule tests only |
| Signed image admitted; unsigned, other signer, by-tag denied | ✔ `hack/e2e-admission.sh` | ✔ `hack/e2e-admission.sh` (real Kyverno, Rekor) + `cosign verify` in release.yml |
| Public URL graded, private IP `BlockedByPolicy` | ✔ `hack/e2e.sh` | ✔ `hack/e2e.sh` |
| Ingress → HeaderScan, garbage-collected with the Ingress | ✔ | ✔ |
| No secrets, no reachable vulns, gosec/trivy clean | ran locally once | ✔ every push |

What remains lab-only: the real Prometheus/Grafana stack (scrape, dashboard,
alert firing), the RBAC can/cannot matrix, Falco alongside the operator.
