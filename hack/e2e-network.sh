#!/usr/bin/env bash
# NetworkPolicy checks for the operator. Needs a CNI that ENFORCES policy
# (Calico; kind's default kindnet would make every BLOCKED check fail).
#
# Egress, probed from INSIDE the operator pod (an ephemeral debug container
# shares the pod's network namespace, so the same policies apply):
#   OPEN    kube-dns :53, SecScan, API server
#   BLOCKED internet, any other pod
# Ingress to /metrics (:8443):
#   OPEN    a pod labelled app.kubernetes.io/name=prometheus in "monitoring"
#   BLOCKED an unlabelled pod in "monitoring", a pod in another namespace
# Positive controls prove the probes can see OPEN at all, so a BLOCKED is
# the policy and not a broken test.
set -uo pipefail
CTX_ARGS=()
if [ -n "${KUBE_CONTEXT:-}" ]; then CTX_ARGS=(--context "$KUBE_CONTEXT"); fi
k() { kubectl "${CTX_ARGS[@]}" "$@"; }
BUSYBOX=${BUSYBOX:-busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec}
OPNS=secscan-operator-system
TNS=netcheck-$RANDOM
fail=0

expect() { # want(OPEN|BLOCKED), description, got
  if [ "$1" = "$3" ]; then echo "PASS  $3  $2"; else echo "FAIL  $3  $2 (want $1)"; fail=1; fi
}

# A restricted-PSA-compliant busybox pod.
pod() { # namespace, name, labels(json), command
  k -n "$1" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $2
  labels: $3
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65534
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: c
      image: $BUSYBOX
      command: ["sh", "-c", "$4"]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities: {drop: ["ALL"]}
EOF
}
probe() { # namespace, pod, host, port -> OPEN|BLOCKED
  if k -n "$1" exec "$2" -- nc -z -w 5 "$3" "$4" >/dev/null 2>&1; then echo OPEN; else echo BLOCKED; fi
}

k create namespace "$TNS" >/dev/null
k label namespace "$TNS" pod-security.kubernetes.io/enforce=restricted >/dev/null
k create namespace monitoring --dry-run=client -o yaml | k apply -f - >/dev/null
cleanup() {
  k delete namespace "$TNS" --wait=false >/dev/null 2>&1
  k -n monitoring delete pod netcheck-prom netcheck-other --wait=false >/dev/null 2>&1
}
trap cleanup EXIT

# Test server (target for "other pod") and clients.
pod "$TNS" server '{"app": "netcheck-server"}' "nc -lk -p 8080 -e true"
pod "$TNS" client '{"app": "netcheck-client"}' "sleep 600"
pod monitoring netcheck-prom '{"app.kubernetes.io/name": "prometheus"}' "sleep 600"
pod monitoring netcheck-other '{"app": "not-prometheus"}' "sleep 600"
k -n "$TNS" wait --for=condition=Ready pod/server pod/client --timeout=120s >/dev/null
k -n monitoring wait --for=condition=Ready pod/netcheck-prom pod/netcheck-other --timeout=120s >/dev/null

SERVER_IP=$(k -n "$TNS" get pod server -o jsonpath='{.status.podIP}')
OP_POD=$(k -n $OPNS get pod -l control-plane=controller-manager -o jsonpath='{.items[0].metadata.name}')
OP_IP=$(k -n $OPNS get pod "$OP_POD" -o jsonpath='{.status.podIP}')
SECSCAN_IP=$(k -n secscan get svc secscan -o jsonpath='{.spec.clusterIP}')

echo "== positive controls (no policy in the way) =="
expect OPEN "test server reachable from a pod in its own namespace" "$(probe "$TNS" client "$SERVER_IP" 8080)"
expect OPEN "internet reachable from a pod without egress policy (1.1.1.1:443)" "$(probe "$TNS" client 1.1.1.1 443)"

echo "== egress from the operator pod =="
dbg=netcheck$RANDOM
k -n $OPNS debug "$OP_POD" --profile=restricted --image="$BUSYBOX" --container="$dbg" -- sleep 600 >/dev/null 2>&1
for _ in $(seq 1 60); do
  s=$(k -n $OPNS get pod "$OP_POD" -o jsonpath="{.status.ephemeralContainerStatuses[?(@.name==\"$dbg\")].state.running.startedAt}")
  [ -n "$s" ] && break; sleep 2
done
opprobe() { if k -n $OPNS exec "$OP_POD" -c "$dbg" -- sh -c "$1" >/dev/null 2>&1; then echo OPEN; else echo BLOCKED; fi; }
expect OPEN    "DNS (kube-dns :53)"                     "$(opprobe 'nslookup secscan.secscan.svc.cluster.local')"
expect OPEN    "SecScan Service :80 -> pod :8000"       "$(opprobe "nc -z -w 5 $SECSCAN_IP 80")"
expect OPEN    "API server (kubernetes.default :443)"   "$(opprobe 'nc -z -w 5 10.96.0.1 443')"
expect BLOCKED "internet (1.1.1.1:443)"                 "$(opprobe 'nc -z -w 5 1.1.1.1 443')"
expect BLOCKED "another pod ($SERVER_IP:8080)"          "$(opprobe "nc -z -w 5 $SERVER_IP 8080")"

echo "== ingress to the operator's /metrics (:8443) =="
expect OPEN    "from a Prometheus pod in monitoring"     "$(probe monitoring netcheck-prom "$OP_IP" 8443)"
expect BLOCKED "from a non-Prometheus pod in monitoring" "$(probe monitoring netcheck-other "$OP_IP" 8443)"
expect BLOCKED "from a pod in namespace $TNS"            "$(probe "$TNS" client "$OP_IP" 8443)"

exit "$fail"
