#!/usr/bin/env bash
# CORE-5292: script/ram-tmp.sh — what it leaves alone, each fallback to the disk,
# and (on Linux, where a private mount is allowed) the RAM folder itself.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/ram-tmp-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

fail() {
  echo "ram-tmp_test: $*" >&2
  exit 1
}
equal() { # equal WHAT WANT GOT
  [ "$2" = "$3" ] || fail "$1: want '$2', got '$3'"
}

unset BEAMFALL_RAM_TMP BEAMFALL_RAM_TMP_DIR RAM_TMP_SIZE_MIB RAM_TMP_MIN_FREE_MIB GOTMPDIR
export TMPDIR="$TMP"
wrapper="$ROOT/script/ram-tmp.sh"

mkdir "$TMP/bin" "$TMP/linux"

# The probe reports its temp folder, or runs the shell command it is given.
bin="$TMP/probe"
cat > "$bin" <<'PROBE'
#!/usr/bin/env bash
if [ $# -gt 0 ]; then eval "$1"; else echo "$TMPDIR"; fi
PROBE
chmod +x "$bin"

printf '#!/bin/sh\necho Darwin\n' > "$TMP/bin/uname"
chmod +x "$TMP/bin/uname"
equal "off Linux" "$TMP" "$(PATH="$TMP/bin:$PATH" "$wrapper" "$bin" 2>&1)"
equal "turned off" "$TMP" "$(BEAMFALL_RAM_TMP=0 "$wrapper" "$bin" 2>&1)"
equal "already in the RAM folder" "$TMP" "$(BEAMFALL_RAM_TMP_DIR=/x "$wrapper" "$bin" 2>&1)"
status=0
"$wrapper" "$bin" 'exit 7' 2> /dev/null || status=$?
equal "exit status" 7 "$status"

fallback() { # fallback REASON [NAME=VALUE...]: the test runs on disk and the note names the reason
  local reason="$1" out
  shift
  out="$(env "$@" "$wrapper" "$bin" 2> "$TMP/note")" || fail "$reason: exited $?"
  equal "$reason: temp folder" "$TMP" "$out"
  grep -qF "temp files on disk: " "$TMP/note" || fail "$reason: no note: $(cat "$TMP/note")"
  grep -qF "$reason" "$TMP/note" || fail "$reason: note says: $(cat "$TMP/note")"
}

if [ "$(uname -s)" != Linux ]; then
  echo "ram-tmp_test: PASS (the mount itself needs Linux)"
  exit 0
fi
if [ "$(id -u)" = 0 ]; then
  fallback "running as root"
  echo "ram-tmp_test: PASS (root's tests stay on disk)"
  exit 0
fi
printf '#!/bin/sh\necho 0\n' > "$TMP/bin/id"
rm "$TMP/bin/uname"
chmod +x "$TMP/bin/id"
fallback "running as root" PATH="$TMP/bin:$PATH"
status=0
RAM_TMP_SIZE_MIB=0 "$wrapper" "$bin" 2> /dev/null || status=$?
equal "unlimited size refused" 2 "$status"
# A PATH without the mount tools.
for tool in bash env id uname; do
  ln -s "$(command -v "$tool")" "$TMP/linux/$tool"
done
fallback "unshare is not installed" PATH="$TMP/linux"
fallback "of memory available" RAM_TMP_MIN_FREE_MIB=999999999
# A cgroup limit below the host's free memory counts too. Needs a systemd user session to set one.
if systemd-run --user --scope -q -p MemoryMax=256M true 2> /dev/null; then
  RAM_TMP_MIN_FREE_MIB=257 systemd-run --user --scope -q -p MemoryMax=256M "$wrapper" "$bin" > /dev/null 2> "$TMP/note"
  grep -Eq 'temp files on disk: (2[0-9]{2}|1?[0-9]{1,2}) MiB of memory available, need 257' "$TMP/note" ||
    fail "cgroup limit ignored: $(cat "$TMP/note")"
fi
# The other cases must not depend on how much memory this host has free.
export RAM_TMP_MIN_FREE_MIB=1 RAM_TMP_SIZE_MIB=16
mkdir "$TMP/refuse"
printf '#!/bin/sh\nexit 1\n' > "$TMP/refuse/unshare"
chmod +x "$TMP/refuse/unshare"
fallback "cannot mount a private tmpfs" PATH="$TMP/refuse:$PATH"
dir="$TMP/bf-ram-$(id -u)"
rm -rf "$dir"
ln -s "$TMP/linux" "$dir"
fallback "cannot use $dir"
rm "$dir"

if ! unshare --user --map-current-user --keep-caps --mount mount -t tmpfs tmpfs "$TMP/linux" 2> /dev/null; then
  echo "ram-tmp_test: PASS (this host allows no private mount, so tests stay on disk)"
  exit 0
fi
# A mount that works in the check and fails for the test itself.
mkdir "$TMP/once"
cat > "$TMP/once/mount" <<MOUNT
#!/bin/sh
[ ! -e "$TMP/once/used" ] || exit 32
: > "$TMP/once/used"
exec "$(command -v mount)" "\$@"
MOUNT
chmod +x "$TMP/once/mount"
fallback "the private tmpfs mount failed" PATH="$TMP/once:$PATH"
equal "RAM folder" "$dir tmpfs" "$("$wrapper" "$bin" 'echo "$TMPDIR $(stat -f -c %T "$TMPDIR")"')"
equal "nothing left outside" "" "$("$wrapper" "$bin" 'touch "$TMPDIR/left"'; ls -A "$dir")"
# t.TempDir is in the RAM folder (it follows GOTMPDIR before TMPDIR), Go's build folder is on disk,
# the user's go settings still apply, and an unchanged package still comes from Go's test cache.
mkdir "$TMP/module"
printf 'module example.com/cached\n' > "$TMP/module/go.mod"
cat > "$TMP/module/cached_test.go" <<'GO'
package cached

import (
	"os"
	"strings"
	"testing"
)

func TestTempDirInRAM(t *testing.T) {
	if ram := os.Getenv("BEAMFALL_RAM_TMP_DIR"); ram == "" || !strings.HasPrefix(t.TempDir(), ram+"/") {
		t.Fatalf("t.TempDir is %s, want it in %q", t.TempDir(), ram)
	}
}
GO
printf 'GOPRIVATE=example.com/private' > "$TMP/goenv"
in_module() { (cd "$TMP/module" && GOENV="$TMP/goenv" GOWORK=off GOFLAGS='' "$wrapper" "$@" 2>&1); }
equal "go settings" "$TMP example.com/private" "$(in_module go env GOTMPDIR GOPRIVATE | paste -sd ' ' -)"
equal "caller's build folder" "$TMP/module" "$(GOTMPDIR="$TMP/module" in_module go env GOTMPDIR)"
mkdir "$TMP/saved"
printf 'GOTMPDIR=%s\n' "$TMP/saved" > "$TMP/goenv"
equal "saved build folder" "$TMP/saved" "$(in_module go env GOTMPDIR)"
out="$(in_module go test .)" || fail "go test in the RAM folder: $out"
out="$(in_module go test .)"
case "$out" in *"(cached)"*) ;; *) fail "a repeated go test was not cached: $out" ;; esac
# Leftover capabilities would let tests bypass file permissions.
equal "capabilities" "0000000000000000" "$("$wrapper" "$bin" "awk '/^Cap/ { print \$2 }' /proc/self/status | sort -u")"
equal "file permissions hold" "denied" \
  "$("$wrapper" "$bin" 'mkdir -m 0 "$TMPDIR/shut"; ls "$TMPDIR/shut" > /dev/null 2>&1 || echo denied')"
status=0
"$wrapper" "$bin" 'exit 7' || status=$?
equal "exit status in the RAM folder" 7 "$status"
# A caller signals the pid it started, so the command must still have it.
"$wrapper" "$bin" 'echo $$ > "'"$TMP"'/pid"; exec sleep 30' &
started=$!
for _ in $(seq 100); do [ -s "$TMP/pid" ] && break; sleep 0.05; done
equal "pid" "$started" "$(cat "$TMP/pid")"
kill "$started"
wait "$started" 2> /dev/null || true
echo "ram-tmp_test: PASS"
