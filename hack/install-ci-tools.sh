#!/usr/bin/env bash
# Installs pinned CI tools into ./bin, each checked against the SHA-256 the
# project publishes. A changed or tampered download fails the build.
#   bash hack/install-ci-tools.sh trivy gitleaks kind
# Linux amd64 only (CI runners). Locally use scoop/brew instead.
set -euo pipefail

TRIVY_VERSION=0.77.0
TRIVY_SHA256=c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6
GITLEAKS_VERSION=8.30.1
GITLEAKS_SHA256=551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb
KIND_VERSION=0.33.0
KIND_SHA256=aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d

BIN=$(pwd)/bin
mkdir -p "$BIN"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

fetch() { # url, sha256, file
  curl -fsSL --retry 3 -o "$TMP/$3" "$1"
  echo "$2  $TMP/$3" | sha256sum -c --quiet -
}

for tool in "$@"; do
  case "$tool" in
    trivy)
      fetch "https://github.com/aquasecurity/trivy/releases/download/v${TRIVY_VERSION}/trivy_${TRIVY_VERSION}_Linux-64bit.tar.gz" \
        "$TRIVY_SHA256" trivy.tgz
      tar -xzf "$TMP/trivy.tgz" -C "$BIN" trivy ;;
    gitleaks)
      fetch "https://github.com/gitleaks/gitleaks/releases/download/v${GITLEAKS_VERSION}/gitleaks_${GITLEAKS_VERSION}_linux_x64.tar.gz" \
        "$GITLEAKS_SHA256" gitleaks.tgz
      tar -xzf "$TMP/gitleaks.tgz" -C "$BIN" gitleaks ;;
    kind)
      fetch "https://github.com/kubernetes-sigs/kind/releases/download/v${KIND_VERSION}/kind-linux-amd64" \
        "$KIND_SHA256" kind
      install -m 0755 "$TMP/kind" "$BIN/kind" ;;
    *) echo "unknown tool: $tool" >&2; exit 1 ;;
  esac
  echo "installed $tool -> $BIN/$tool"
done
