#!/usr/bin/env bash
# Pins config/overlays/lab to the digest a release tag points to, after
# checking that the digest carries the release workflow's signature.
#   bash hack/pin.sh ghcr.io/vladyslav-krutii/secscan-operator 0.1.0
set -euo pipefail
IMAGE=${1:?image}; TAG=${2:?tag, e.g. 0.1.0}
d=$(docker buildx imagetools inspect "$IMAGE:$TAG" --format '{{json .Manifest.Digest}}' | tr -d '"')
cosign verify "$IMAGE@$d" \
  --certificate-identity-regexp '^https://github\.com/vladyslav-krutii/secscan-operator/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com >/dev/null
sed -i "s#digest: sha256:[0-9a-f]* \# .*#digest: $d \# $TAG#" config/overlays/lab/kustomization.yaml
echo "pinned $IMAGE@$d ($TAG), signature verified"
