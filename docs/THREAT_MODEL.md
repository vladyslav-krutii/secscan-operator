# Threat model

Scope: secscan-operator (the `HeaderScan` CRD, its two controllers, the
`secscan` CLI), its deployment in the lab cluster and its CI/release
pipeline, as of 2026-12-01. SecScan's own threats (SSRF guard, rate limit,
its pod) are in [SecScan's threat model](https://github.com/vladyslav-krutii/secscan/blob/main/docs/THREAT_MODEL.md);
the cluster controls (PSA, Kyverno, Falco, Calico) in the
[lab's](https://github.com/vladyslav-krutii/k8s-attack-defense-lab/blob/main/docs/THREAT_MODEL.md).

Method: STRIDE per trust boundary. Every control names where it is
implemented and **how it is verified**: a Go test (`go test`, envtest), a
promtool rule test, a CI gate, a check script (`hack/e2e*.sh`, run in CI on
kind + Calico + Kyverno **and** live in the lab) or a live check in the lab
only. "Review only" means nothing automated checks it.

**Why this component deserves a threat model:** an operator is a
privileged, always-on in-cluster component. It watches every namespace,
writes objects on its own and turns user input (a URL in a custom resource
or an Ingress annotation) into network requests. That is three classic
risks at once: RBAC abuse, SSRF by proxy and supply chain.

## System and trust boundaries

```mermaid
flowchart LR
    tenant([Namespace user]) -- "TB1: HeaderScan / Ingress annotation" --> api[(K8s API server)]
    api -- watch --> op["secscan-operator pod"]
    op -- "TB4: status, Events, HeaderScans (RBAC)" --> api
    op -- "TB2: GET /scan?url= (in-cluster HTTP)" --> ss["SecScan API pod"]
    ss -- "TB3: SecScan's own boundary" --> target((Target site))
    prom["Prometheus (monitoring)"] -- "TB5: HTTPS /metrics + token" --> op
    dev([Maintainer]) -- "TB6: tag v*" --> ci["GitHub Actions release.yml"]
    ci -- "TB7: OIDC → Fulcio → Rekor; push" --> ghcr[("GHCR")]
    ghcr -- "TB8: Kyverno verifies signature" --> op
```

| Asset | Why it matters |
|---|---|
| The operator's ServiceAccount token | cluster-wide read of Ingresses and write of HeaderScans |
| The internal network (API server, pods, cloud metadata) | a scanner-driving component is a natural SSRF proxy |
| SecScan's availability and its rate-limit budget | shared by everyone who scans |
| Grades and alerts (status, metrics) | people trust them to decide whether a site is safe |
| The operator image and its signing identity | whoever controls them runs code with the operator's rights |

## Threats and controls

Links: [`internal/controller/`](../internal/controller), [`pkg/secscan/`](../pkg/secscan),
[`api/v1alpha1/`](../api/v1alpha1), [`config/`](../config),
[`hack/e2e*.sh`](../hack), [RBAC.md](RBAC.md), [SECURITY.md](SECURITY.md).

### TB1 / TB2 / TB3: user input → operator → SecScan → target

| # | STRIDE | Threat | Control | Where | Verified by |
|---|---|---|---|---|---|
| O1 | **I** / E | **SSRF via the CRD**: `spec.url` (or an Ingress host) aimed at the API server, a Service, `10.x`, `169.254.169.254` | the operator **never fetches the URL itself**; it asks SecScan, whose guard refuses non-public targets; refusal → `BlockedByPolicy=True`, grade cleared, **not retried** | `headerscan_controller.go` `applyScanResult`; SecScan `scanner.py` | `TestReconcileBlockedByPolicy`; `hack/e2e.sh` (private IP → `BlockedByPolicy`, CI + lab) |
| O2 | I / E | A bug lets the operator itself connect somewhere it should not | **egress NetworkPolicy**: only kube-dns, SecScan pods `:8000`, API server endpoint `:6443`; no internet, no other pods | `config/network-policy/allow-egress.yaml` | `hack/e2e-network.sh`: internet and another pod BLOCKED, with positive controls (CI on Calico + lab) |
| O3 | I | Credentials put into a URL end up readable by everyone with `get headerscans` | CEL rule rejects `user:pass@` | `headerscan_types.go` | `TestInvalidSpecsAreRejected/credentials` (envtest) |
| O4 | **D** | Using the operator to flood SecScan or a target: many HeaderScans, short intervals | `interval` ≥ 5m (CEL); **one** client for all targets with a 10/min token bucket (burst 1); backoff with jitter; `Retry-After` honoured; ≥ 30 s after any failure; blocked targets never retried | `headerscan_types.go`, `pkg/secscan/client.go`, `cmd/main.go` | `TestInvalidSpecsAreRejected/interval_1m`, `TestRateLimiterSpacesRequests`, `TestScanLongRetryAfterReturnsToCaller`, `TestReconcileRateLimitedRequeuesWithRetryAfter` |
| O5 | S / T | A **spoofed or compromised SecScan endpoint** feeds the operator: redirects to internal hosts, huge bodies, nonsense grades | redirects never followed; body capped at 1 MiB; grade must be A–F and score 0–100; egress allows only pods labelled `app=secscan` in `secscan` (whose admission requires SecScan's signature) | `pkg/secscan/client.go`; SecScan `k8s/policy` | `TestScanDoesNotFollowRedirects`, `TestScanRejectsBadResults` |
| O6 | D | One slow or hostile target ties up the operator | per-request timeout 30 s, whole reconcile 2 min, long waits become a requeue instead of a blocked worker | `headerscan_controller.go`, `pkg/secscan/client.go` | `TestScanContextCancelledDuringBackoff`, `TestScanLongRetryAfterReturnsToCaller` |

### TB1 / TB4: the operator's objects and rights in the cluster

| # | STRIDE | Threat | Control | Where | Verified by |
|---|---|---|---|---|---|
| O7 | **T** | A user **fakes a grade A** to silence an alert | `status` is a subresource: editing a HeaderScan cannot change it; the helper editor role has no `status` update | CRD `subresources.status`; `config/rbac/headerscan_editor_role.yaml` | `TestStatusCannotBeSetThroughMainResource` (envtest) |
| O8 | T / E | **Hijack a hand-made HeaderScan** by creating an Ingress whose generated name collides with it | the Ingress controller refuses any existing object it does not control (`SetControllerReference` alone would adopt an ownerless object) | `ingress_controller.go` `ensureHeaderScan` | `TestIngressDoesNotTakeOverForeignHeaderScan` |
| O9 | T | **Delete someone's HeaderScan** by forging the `secscan.dev/ingress-uid` label | deletion needs the label **and** a controller ownerReference with the Ingress UID | `ingress_controller.go` `deleteLeftovers` | `TestIngressDoesNotTakeOverForeignHeaderScan` (opt-out run with a forged label) |
| O10 | **E** | **RBAC abuse** after the operator is compromised | least privilege, every verb justified; no Secrets, Pods, ConfigMaps, exec, RBAC objects; Leases only in its namespace | `config/rbac/`, [RBAC.md](RBAC.md) | `kubectl auth can-i` matrix as the ServiceAccount (**lab only**); CI: the operator works with exactly these rights |
| O11 | E | Container breakout / persistence from a compromised process | distroless nonroot, read-only root FS, no capabilities, no privilege escalation, seccomp; PSA `restricted` enforced | `config/manager/manager.yaml`, `config/namespace/` | pod admitted under PSA restricted (CI + lab); image user check in CI; trivy config |
| O12 | I / D | A tenant uses Ingress annotations to make SecScan scan arbitrary **public** hosts | opt-in only with the exact value `"true"`; same rate limits as O4; private hosts still refused; can be switched off: `--enable-ingress-discovery=false` | `ingress_controller.go`, `cmd/main.go` | `TestIngressWithoutAnnotationIsIgnored`; accepted risk below |

### TB5: metrics

| # | STRIDE | Threat | Control | Where | Verified by |
|---|---|---|---|---|---|
| O13 | I | Anyone in the cluster reads `/metrics` (targets, grades) | HTTPS + bearer token, TokenReview + SubjectAccessReview (`get /metrics`); **ingress NetworkPolicy** only from Prometheus pods in `monitoring` | `cmd/main.go`, `config/network-policy/allow-metrics-from-monitoring.yaml` | `hack/e2e-network.sh` (other namespace and non-Prometheus pod BLOCKED, CI + lab); Prometheus target `up` (lab) |
| O14 | **R** / D | A degrading site or a failing pipeline goes unnoticed | metrics per target; alerts `SecScanGradeBelowMinimum`, `SecScanTargetBlocked`, `SecScanScanStale`, `SecScanScansFailing`; a Kubernetes Event per scan | `metrics.go`, `config/monitoring/` | promtool tests (fire **and** stay silent); alerts firing in the lab |
| O15 | T | Alert fires on missing data or never clears | no grade series before the first grade; series dropped on delete / URL change; gauges rebuilt from status after restarts | `metrics.go` | `TestMetricsBlockedTarget`, `TestMetricsFollowURLChangeAndDeletion`, `TestMetricsRestoredWithoutScanning` |

### TB6–TB8: supply chain

| # | STRIDE | Threat | Control | Where | Verified by |
|---|---|---|---|---|---|
| S1 | **T** | An **unsigned or modified image** runs as the operator | Kyverno `NamespacedImageValidatingPolicy`: every image in the namespace must be signed keyless and referenced **by digest**; applied before the workload | `config/policy/` | `hack/e2e-admission.sh`: unsigned DENIED, by-tag DENIED (CI + lab) |
| S2 | **S** | An image **signed by someone else** (another workflow, branch, repo - even SecScan's CI) | signer identity regex: this repo's `release.yml` on a `v*` tag + GitHub OIDC issuer + Rekor | `config/policy/verify-image-signature.yaml` | `hack/e2e-admission.sh`: other signer DENIED with "expected SAN value" (CI + lab); `cosign verify` in `release.yml` |
| S3 | T | Vulnerable dependency or base image | govulncheck (reachable code), trivy fs, trivy image as CI gates; base images by digest | `.github/workflows/ci.yml` | CI `security` / `image` jobs; govulncheck found 8 reachable vulns at the start of Phase 6 → fixed → 0 |
| S4 | T | Compromised build tool or action | actions pinned by commit SHA; CI binaries SHA-256 checked; Go toolchain pinned in `go.mod`; `go.sum` | workflows, `hack/install-ci-tools.sh` | review only (pins are visible in the files) |
| S5 | I | Secrets committed to git | gitleaks over the whole history | CI `security` | every push |
| S6 | E | A workflow token used for more than intended | `permissions: {}` at workflow level, minimal per job; `id-token: write` and `packages: write` only in the release job; `persist-credentials: false` | workflows | review only |
| S7 | T | A **moved tag** points the cluster at other content | deployment and policy use digests only; `make pin` verifies the signature before pinning | `config/overlays/lab`, `hack/pin.sh` | by-tag DENIED in `hack/e2e-admission.sh` |
| S8 | R | No record of what a release contains | SPDX SBOM per CLI archive (Syft) and an SBOM attestation on the image; signed `checksums.txt` | `.goreleaser.yaml` | `cosign verify-blob` in `release.yml` |

## Accepted risks and known limits

| Risk | Why accepted | What would fix it |
|---|---|---|
| Operator → SecScan is **plain HTTP** inside the cluster | both ends are pinned by NetworkPolicy and signed images; no secret travels (the URL is already in a CR) | a service mesh or TLS on SecScan with a cluster CA |
| Prometheus scrapes with `insecureSkipVerify` | the token is still checked; only endpoint spoofing towards Prometheus is open | cert-manager certificate + CA in the ServiceMonitor |
| "Prometheus" is identified by a **pod label** in `monitoring` | creating a pod there needs write access to that namespace; `/metrics` also checks the token | a dedicated, label-locked namespace or mTLS |
| The operator reads **every Ingress** and can create/delete HeaderScans in **every namespace** | needed for discovery; no Secrets involved | `--enable-ingress-discovery=false` and drop those verbs; or a namespace allowlist |
| Any `v*` tag pushed to this repo is a trusted release | the repo's tag rights are the root of trust | tag protection rules, required reviews, a release environment with approvers |
| Admission depends on Rekor/Fulcio/GHCR being reachable (`failurePolicy: Fail`) | fail closed is the safer default | a private Sigstore / registry mirror |
| SecScan's rate limit is keyed on the operator **pod IP**; a restart gets a fresh budget | the operator's own client-side limiter still applies | rate limiting by authenticated client identity |
| CI's e2e uses a Prometheus *look-alike* pod, not the real stack | the real stack is checked in the lab | add `make monitoring` to the CI job (slower) |
| RBAC can/cannot matrix and alert firing are checked **in the lab only** | they need the live stack; documented with date | script them into CI |
