#!/usr/bin/env bash
# Kyverno admission checks for the operator's namespace (config/policy must
# be applied and READY). kubectl run --dry-run=server: the request goes
# through the whole admission chain, webhooks included, but nothing is
# created. Test pods carry a "restricted" securityContext, so a denial comes
# from Kyverno, not from Pod Security Admission.
#
#   ADMITTED  the release image, signed keyless by release.yml on a v* tag
#   DENIED    an unsigned image (by digest)
#   DENIED    an image signed by a DIFFERENT identity (SecScan's CI)
#   DENIED    an image referenced by tag instead of digest
set -uo pipefail
CTX_ARGS=()
if [ -n "${KUBE_CONTEXT:-}" ]; then CTX_ARGS=(--context "$KUBE_CONTEXT"); fi
k() { kubectl "${CTX_ARGS[@]}" "$@"; }
NS=secscan-operator-system
SIGNED=${SIGNED_IMAGE:-ghcr.io/vladyslav-krutii/secscan-operator@sha256:fae8ffc2917e11b768d6d7a9f81e76119afb6c9796b679cfd4e0a6a770217bdc}
UNSIGNED=docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec
OTHER_SIGNER=ghcr.io/vladyslav-krutii/secscan@sha256:91d9f1653a4f6b57bff9124de7083195fcd845e16a815cb744c4bf64d5dd3c4e
BY_TAG=ghcr.io/vladyslav-krutii/secscan-operator:0.1.0-rc.1
fail=0

k -n $NS wait nivpol/secscan-operator-verify-image-signature \
  --for=jsonpath='{.status.conditionStatus.ready}'=true --timeout=120s >/dev/null || {
  echo "FAIL  Kyverno policy is not ready"; exit 1; }

try() { # want(ADMITTED|DENIED), description, image, expected text in the denial
  local name=admission-$RANDOM out got
  out=$(k -n $NS run "$name" --image="$3" --restart=Never \
    --overrides='{"spec":{"automountServiceAccountToken":false,"securityContext":{"runAsNonRoot":true,"runAsUser":65532,"seccompProfile":{"type":"RuntimeDefault"}},"containers":[{"name":"'"$name"'","image":"'"$3"'","securityContext":{"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true,"capabilities":{"drop":["ALL"]}}}]}}' \
    --dry-run=server 2>&1)
  if echo "$out" | grep -q "created (server dry run)"; then got=ADMITTED; else got=DENIED; fi
  if [ "$got" = "$1" ] && { [ -z "${4:-}" ] || echo "$out" | grep -q "$4"; }; then
    echo "PASS  $got  $2"
  else
    echo "FAIL  $got  $2 (want $1${4:+, reason containing \"$4\"})"; fail=1
  fi
  [ "$got" = DENIED ] && echo "      $(echo "$out" | grep -o 'failed: .*' | cut -c1-220)"
}

try ADMITTED "signed by release.yml on a v* tag"          "$SIGNED"
try DENIED   "unsigned image, by digest"                  "$UNSIGNED"     "is not signed by"
try DENIED   "signed by another identity (SecScan's CI)"  "$OTHER_SIGNER" "expected SAN value"
try DENIED   "our image, but by tag (not digest)"         "$BY_TAG"       "does not have a digest"
exit "$fail"
