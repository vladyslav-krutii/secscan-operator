#!/usr/bin/env bash
# End-to-end check on a running cluster with SecScan and the operator
# deployed (CI: kind; also works in the lab):
#   1. a HeaderScan for a public URL gets a grade and a Ready condition
#   2. a HeaderScan for a private IP gets BlockedByPolicy=True from SecScan
#   3. an annotated Ingress gets an owned HeaderScan, which is deleted when
#      the Ingress is deleted (ownerReferences + garbage collection)
# Exit code 0 = all passed. On failure it prints what it saw and the logs.
set -uo pipefail
CTX_ARGS=()
if [ -n "${KUBE_CONTEXT:-}" ]; then CTX_ARGS=(--context "$KUBE_CONTEXT"); fi
k() { kubectl "${CTX_ARGS[@]}" "$@"; }
NS=e2e-$RANDOM
PUBLIC_URL=${PUBLIC_URL:-https://example.com}
fail=0

wait_for() { # description, timeout seconds, command...
  local what=$1 timeout=$2; shift 2
  for _ in $(seq 1 "$timeout"); do
    if "$@" >/dev/null 2>&1; then echo "PASS  $what"; return 0; fi
    sleep 1
  done
  echo "FAIL  $what"; fail=1; return 1
}

k create namespace "$NS" >/dev/null
trap 'k delete namespace "$NS" --wait=false >/dev/null 2>&1' EXIT

cat <<EOF | k apply -n "$NS" -f - >/dev/null
apiVersion: secscan.dev/v1alpha1
kind: HeaderScan
metadata: {name: public}
spec: {url: "$PUBLIC_URL", interval: 1h, minGrade: F}
---
apiVersion: secscan.dev/v1alpha1
kind: HeaderScan
metadata: {name: private}
spec: {url: "http://10.0.0.1", interval: 1h}
EOF

has_grade() { [ -n "$(k -n "$NS" get hs public -o jsonpath='{.status.grade}')" ]; }
ready_true() { [ "$(k -n "$NS" get hs public -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" = True ]; }
blocked() { [ "$(k -n "$NS" get hs private -o jsonpath='{.status.conditions[?(@.type=="BlockedByPolicy")].status}')" = True ]; }

wait_for "public URL scanned: status.grade is set"            180 has_grade
wait_for "public URL: Ready=True (grade >= minGrade F)"       30  ready_true
wait_for "private IP: BlockedByPolicy=True (SecScan SSRF guard)" 180 blocked

# Ingress auto-discovery and cleanup.
cat <<EOF | k apply -n "$NS" -f - >/dev/null
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: shop
  annotations: {secscan.dev/scan: "true"}
spec:
  rules:
    - host: shop.example.com
      http:
        paths:
          - {path: /, pathType: Prefix, backend: {service: {name: shop, port: {number: 80}}}}
EOF
owned() { [ "$(k -n "$NS" get hs -l secscan.dev/ingress-uid -o name | wc -l)" -eq 1 ]; }
none_owned() { [ "$(k -n "$NS" get hs -l secscan.dev/ingress-uid -o name | wc -l)" -eq 0 ]; }
wait_for "annotated Ingress: one owned HeaderScan created" 60 owned
k -n "$NS" delete ingress shop >/dev/null
wait_for "Ingress deleted: its HeaderScan garbage-collected" 60 none_owned

echo
k -n "$NS" get hs
if [ "$fail" -ne 0 ]; then
  echo "--- conditions"
  k -n "$NS" get hs -o jsonpath='{range .items[*]}{.metadata.name}: {range .status.conditions[*]}{.type}={.status}/{.reason} {end}{"\n"}{end}'
  echo "--- operator logs"
  k -n secscan-operator-system logs deploy/secscan-operator-controller-manager --tail=50
fi
exit "$fail"
