#!/usr/bin/env bash
# Cross-compile containerd-shim-vesper-v2 (Go, static linux/arm64) into build/shim/ for the guest overlay.
# Usage: build-shim.sh   (needs the Go toolchain; version stamped from git)
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${ROOT_DIR}/build/shim/containerd-shim-vesper-v2"
command -v go >/dev/null || { echo "build-shim: go toolchain not found (see docs/contribute/development.md)" >&2; exit 2; }
mkdir -p "${ROOT_DIR}/build/shim"
VERSION="$(git -C "${ROOT_DIR}" rev-parse --short HEAD 2>/dev/null || echo dev)"
cd "${ROOT_DIR}/shim"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid= -X github.com/cityhunteur/vesper/shim/internal/manager.Version=${VERSION}" \
  -o "${OUT}" ./cmd/containerd-shim-vesper-v2
echo "built ${OUT} ($(stat -f %z "${OUT}" 2>/dev/null || stat -c %s "${OUT}") bytes, version ${VERSION})"

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-console" ./cmd/vesper-console

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-authz" ./cmd/vesper-authz

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-runc" ./cmd/vesper-runc

# The sandbox and test probe of the per-microVM share server (ADR 0009, GH #160 M3).
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-unfs" ./cmd/vesper-unfs
# The guest side of UDP published ports (TD-037, D-077); vesper-port-relay-conn runs it.
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-udp-relay" ./cmd/vesper-udp-relay
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-stream-relay" ./cmd/vesper-stream-relay
# The read-only view of Docker's API for containers (D-127); etc/init.d/vesper-docker-ro runs it.
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-docker-ro" ./cmd/vesper-docker-ro
# The DNS forwarder for containers (TD-039, D-117); etc/init.d/vesper-dns runs it.
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-dns" ./cmd/vesper-dns
# The chroot-confined Firecracker snapshot create/restore helper (TD-100).
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath \
  -ldflags="-s -w -buildid=" -o "${ROOT_DIR}/build/shim/vesper-warm" ./cmd/vesper-warm
