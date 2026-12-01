#!/usr/bin/env bash
# Renders an overlay with the API server's real address filled into the
# egress NetworkPolicy, on stdout:
#   bash hack/render-overlay.sh config/overlays/lab | kubectl apply -f -
#
# Why: NetworkPolicy is evaluated after the Service's DNAT, so the operator's
# traffic to kubernetes.default (10.96.0.1:443) is seen going to the API
# server's endpoint (e.g. 172.18.0.3:6443). That address differs per
# cluster, so it is read from the "kubernetes" EndpointSlice at deploy time.
# A NetworkPolicy cannot select the API server by label (it is not a pod).
set -euo pipefail

OVERLAY=${1:?usage: $0 <kustomize overlay dir>}
CONTEXT_ARGS=()
if [ -n "${KUBE_CONTEXT:-}" ]; then CONTEXT_ARGS=(--context "$KUBE_CONTEXT"); fi

ips=$(kubectl "${CONTEXT_ARGS[@]}" -n default get endpointslices \
  -l kubernetes.io/service-name=kubernetes \
  -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}{"\n"}{end}' | sort -u)
port=$(kubectl "${CONTEXT_ARGS[@]}" -n default get endpointslices \
  -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].ports[0].port}')

count=$(printf '%s\n' "$ips" | grep -c . || true)
if [ "$count" -ne 1 ]; then
  # Several control-plane nodes would need one ipBlock each; the lab has one.
  echo "render-overlay: expected exactly 1 API server endpoint, got $count: $ips" >&2
  exit 1
fi
if [ "$port" != "6443" ]; then
  echo "render-overlay: API server endpoint port is $port, the policy allows 6443" >&2
  exit 1
fi
echo "render-overlay: API server endpoint $ips:$port" >&2

kubectl kustomize "$OVERLAY" | sed "s#API_SERVER_CIDR#${ips}/32#"
