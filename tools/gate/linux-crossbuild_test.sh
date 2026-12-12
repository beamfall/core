#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$TMP/bin"
cat >"$TMP/bin/go" <<'EOF2'
#!/usr/bin/env bash
printf '%s %s %s\n' "$GOOS" "$GOARCH" "$*" >>"$MOCK_GO_LOG"
if [[ "${MOCK_FAIL_ARCH:-}" == "$GOARCH" ]]; then
  echo "mount_capabilities_unix.go:12: cannot use stat.Dev" >&2
  exit 2
fi
EOF2
chmod +x "$TMP/bin/go"

run_check() {
  MOCK_GO_LOG="$TMP/go.log" PATH="$TMP/bin:$PATH" "$ROOT/tools/gate/linux-crossbuild.sh"
}

: >"$TMP/go.log"
run_check
grep -Fxq "linux amd64 build ./..." "$TMP/go.log"
grep -Fxq "linux arm64 build ./..." "$TMP/go.log"

for arch in amd64 arm64; do
  : >"$TMP/go.log"
  if MOCK_FAIL_ARCH="$arch" run_check >"$TMP/out" 2>"$TMP/err"; then
    echo "linux crossbuild accepted a failing linux/$arch build" >&2
    exit 1
  fi
  grep -Fq "mount_capabilities_unix.go" "$TMP/err"
  grep -Fq "failed for linux/$arch" "$TMP/err"
done

# The gate must run the step unscoped.
if ! grep -Eq '^run_step "linux crossbuild" tools/gate/linux-crossbuild\.sh$' "$ROOT/tools/gate/gate.sh"; then
  echo "gate.sh does not run the linux crossbuild step unscoped" >&2
  exit 1
fi
echo "linux crossbuild selftest: OK"
