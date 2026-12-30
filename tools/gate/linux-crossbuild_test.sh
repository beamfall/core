#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$TMP/bin"
cat >"$TMP/bin/go" <<'EOF2'
#!/usr/bin/env bash
printf '%s %s %s\n' "$GOOS" "$GOARCH" "$*" >>"$MOCK_GO_LOG"
if [[ -n "${MOCK_WAIT_DIR:-}" ]]; then
  sleep 90 &
  printf '%s %s\n' "$$" "$!" >"$MOCK_WAIT_DIR/$GOARCH"
  wait
  exit 0
fi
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

# Interrupt the entry point alone while both fake builds have live children.
MOCK_GO_LOG="$TMP/go.log" PATH="$TMP/bin:$PATH" python3 - "$ROOT" "$TMP" <<'PYTEST'
import os
from pathlib import Path
import signal
import subprocess
import sys
import time

def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False

for sig in (signal.SIGTERM, signal.SIGINT):
    directory = Path(sys.argv[2]) / sig.name
    directory.mkdir()
    proc = subprocess.Popen(
        [str(Path(sys.argv[1]) / "tools/gate/linux-crossbuild.sh")],
        env=dict(os.environ, MOCK_WAIT_DIR=str(directory)), start_new_session=True,
    )
    pids = []
    try:
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            pids = [int(pid) for f in directory.iterdir() for pid in f.read_text().split()]
            if len(pids) == 4 and all(map(alive, pids)):
                break
            if proc.poll() is not None:
                raise SystemExit("crossbuild fixture exited before interrupt")
            time.sleep(0.05)
        else:
            raise SystemExit("both builds and their children must start")
        proc.send_signal(sig)
        if proc.wait(timeout=20) == 0:
            raise SystemExit(f"accepted {sig.name} as a passing build")
        deadline = time.monotonic() + 5
        while any(map(alive, pids)) and time.monotonic() < deadline:
            time.sleep(0.05)
        if any(map(alive, pids)):
            raise SystemExit(f"{sig.name} left a crossbuild process running")
    finally:
        if proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=20)
        # Only the isolated fixture group can be signalled on a failed probe.
        if any(map(alive, pids)):
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
PYTEST

# The gate must run the step unscoped.
if ! grep -Eq '^run_step "linux crossbuild" tools/gate/linux-crossbuild\.sh$' "$ROOT/tools/gate/gate.sh"; then
  echo "gate.sh does not run the linux crossbuild step unscoped" >&2
  exit 1
fi
echo "linux crossbuild selftest: OK"
