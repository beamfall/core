#!/usr/bin/env bash
# Compile every package for Linux amd64 and arm64, so a Linux-only build break
# (a syscall field or build tag the darwin host never sees) turns the gate red
# instead of shipping green (BUGREV0926-FU-CORE-GATE-LINUX-CROSSBUILD-1).
# Unscoped: it runs on every gate, beside "go build".
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# The two compiler trees must retire together even on direct invocation.
if [[ "${LINUX_CROSSBUILD_SUPERVISED:-0}" != 1 ]]; then
  exec python3 "$ROOT/script/test-process-supervisor.py" LINUX_CROSSBUILD_SUPERVISED "$0" "$@"
fi
cd "$ROOT"

status=0
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./... >"$tmp_dir/amd64.err" 2>&1 &
pid_amd64=$!
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./... >"$tmp_dir/arm64.err" 2>&1 &
pid_arm64=$!

rc_amd64=0; wait "$pid_amd64" || rc_amd64=$?
rc_arm64=0; wait "$pid_arm64" || rc_arm64=$?

if [ "$rc_amd64" -ne 0 ]; then
  cat "$tmp_dir/amd64.err" >&2
  echo "linux crossbuild: go build ./... failed for linux/amd64" >&2
  status=1
fi
if [ "$rc_arm64" -ne 0 ]; then
  cat "$tmp_dir/arm64.err" >&2
  echo "linux crossbuild: go build ./... failed for linux/arm64" >&2
  status=1
fi
exit "$status"
