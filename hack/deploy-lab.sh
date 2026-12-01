#!/usr/bin/env bash
# Deploys the operator into the lab cluster in the order that keeps the
# admission check meaningful:
#   1. namespace + Kyverno signature policy, and wait until it is READY
#   2. the operator (signed image, pinned by digest), API server address
#      filled into the egress NetworkPolicy
#   3. monitoring objects (if the lab's Prometheus Operator is installed)
# Run from WSL/Linux: make deploy-lab   (KUBE_CONTEXT defaults to kind-k8s-lab)
set -euo pipefail
export KUBE_CONTEXT=${KUBE_CONTEXT:-kind-k8s-lab}
OVERLAY=${OVERLAY:-config/overlays/lab}
K="kubectl --context $KUBE_CONTEXT"
NS=secscan-operator-system

echo "==> 1. policy first"
$K apply -k config/policy
$K -n $NS wait nivpol/secscan-operator-verify-image-signature \
  --for=jsonpath='{.status.conditionStatus.ready}'=true --timeout=90s

echo "==> 2. operator ($OVERLAY)"
bash hack/render-overlay.sh "$OVERLAY" | $K apply -f -
$K -n $NS rollout status deploy/secscan-operator-controller-manager --timeout=180s

if $K get crd servicemonitors.monitoring.coreos.com >/dev/null 2>&1; then
  echo "==> 3. monitoring"
  $K apply -k config/monitoring
else
  echo "==> 3. skipped: no Prometheus Operator (make monitoring in the lab)"
fi
