# RBAC — every permission and why

The operator runs as ServiceAccount
`secscan-operator-system/secscan-operator-controller-manager`. It is a
privileged in-cluster component (it watches every namespace), so each verb
below is there for a named reason, and the "must be no" list was checked on
the live lab cluster with `kubectl auth can-i --as=<that ServiceAccount>`
(2026-12-01).

Source of truth: the `+kubebuilder:rbac` markers in
`internal/controller/*.go` → `config/rbac/role.yaml` (generated,
`make manifests`), plus the hand-written roles in `config/rbac/`.

## ClusterRole `manager-role` (bound cluster-wide)

| API group | Resource | Verbs | Why | Used by |
|---|---|---|---|---|
| `secscan.dev` | `headerscans` | `get`, `list`, `watch` | the informer cache that drives reconciliation; HeaderScans live in any namespace | HeaderScan controller |
| `secscan.dev` | `headerscans` | `create`, `update`, `patch`, `delete` | create/update one HeaderScan per Ingress host; delete leftovers when a host or the annotation is removed | Ingress discovery |
| `secscan.dev` | `headerscans/status` | `get`, `update`, `patch` | write grade, score, conditions (merge patch). Separate subresource: the right to edit a spec does not give the right to fake a grade, and vice versa | HeaderScan controller |
| `networking.k8s.io` | `ingresses` | `get`, `list`, `watch` | find annotated Ingresses. **Read only**: the operator never changes an Ingress | Ingress discovery |
| `events.k8s.io` | `events` | `create`, `patch` | `kubectl describe` shows scans and discovery; `patch` because repeated events are aggregated into one | both controllers |

Deliberately **not** granted (kubebuilder's scaffold had some of them):
`headerscans/finalizers` (ownerReferences + GC clean up, no finalizer is
used), `*` on anything, Secrets, ConfigMaps, Pods, Services.

`--enable-ingress-discovery=false` makes the second and fourth rows unused;
a stricter install can drop them from the role (the CRD-only mode needs
just `get/list/watch` + `status`).

## Role `leader-election-role` (operator namespace only)

| API group | Resource | Verbs | Why |
|---|---|---|---|
| `coordination.k8s.io` | `leases` | `get`, `create`, `update` | client-go's LeaseLock: read the lease, create it once, renew it. Verified live: "Successfully acquired lease" with exactly these verbs |
| `""` | `events` | `create`, `patch` | the leader-election library records "became leader" as a core Event |

Trimmed from the scaffold: ConfigMaps entirely (controller-runtime ≥ 0.16
uses only Leases) and `list/watch/patch/delete` on Leases.

## ClusterRole `metrics-auth-role`

| API group | Resource | Verbs | Why |
|---|---|---|---|
| `authentication.k8s.io` | `tokenreviews` | `create` | `/metrics` checks the caller's bearer token |
| `authorization.k8s.io` | `subjectaccessreviews` | `create` | … and asks the API server whether that caller may `get /metrics` |

These two let the operator *ask* questions about other identities; they do
not give it any of those identities' rights.

## ClusterRole `metrics-reader` (not bound to the operator)

`get` on the non-resource URL `/metrics`. Bound by
`config/monitoring/metrics-reader-binding.yaml` to the lab's Prometheus
ServiceAccount only.

## Helper roles (not bound to anything)

`headerscan-admin-role`, `headerscan-editor-role`, `headerscan-viewer-role`
are for cluster admins to grant **people** access to HeaderScans. The
editor/viewer roles give `get` on `status` but never `update`: only the
operator writes grades.

## Checked live: what the ServiceAccount can NOT do

```
no   get secrets -n secscan
no   list secrets --all-namespaces
no   create pods -n secscan-operator-system
no   create pods/exec -n secscan
no   update / delete ingresses
no   get configmaps -n secscan-operator-system
no   update leases -n kube-system
no   create networkpolicies -n secscan-operator-system
no   delete namespaces
no   escalate clusterroles
no   create clusterrolebindings
no   update headerscans/finalizers
```

Re-run: `kubectl auth can-i <verb> <resource> --as=system:serviceaccount:secscan-operator-system:secscan-operator-controller-manager`
(use `--subresource=status` rather than `headerscans/status`, which
`kubectl auth can-i` can misparse when the group is spelled out).

## What a compromised operator could still do

Honest residual risk (see THREAT_MODEL.md, Phase 7):

- read every Ingress in the cluster (hosts, annotations; no Secrets);
- create/delete HeaderScans in any namespace → make SecScan scan arbitrary
  **public** hosts at ≥ 5 min intervals, under the shared 10/min limit;
  private targets are still refused by SecScan;
- write fake grades into status → misleading dashboards/alerts.

Network policy limits it further: its pod can only reach DNS, SecScan and
the API server (no internet, no other pods, no cloud metadata).
