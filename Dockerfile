# Operator (manager) image. Hardened further in Phase 6 (SBOM, signing).
# Base images are pinned by digest: a tag can be moved to other content,
# a digest cannot. Update with:
#   docker buildx imagetools inspect golang:1.27.4-bookworm

# --- build stage -------------------------------------------------------------
FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Dependencies first: this layer is cached until go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

# Source (.dockerignore keeps out everything but non-test Go files).
COPY . .

# CGO off: a static binary that needs no libc in the runtime image.
# -trimpath: no local paths in the binary (reproducible builds).
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o manager ./cmd

# --- runtime stage -----------------------------------------------------------
# distroless/static: no shell, no package manager, runs as UID 65532.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]
