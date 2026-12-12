#!/usr/bin/env bash
# Compile every package for Linux amd64 and arm64, so a Linux-only build break
# (a syscall field or build tag the darwin host never sees) turns the gate red
# instead of shipping green (BUGREV0926-FU-CORE-GATE-LINUX-CROSSBUILD-1).
# Unscoped: it runs on every gate, beside "go build".
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

status=0
for arch in amd64 arm64; do
  if ! CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build ./...; then
    echo "linux crossbuild: go build ./... failed for linux/$arch" >&2
    status=1
  fi
done
exit "$status"
