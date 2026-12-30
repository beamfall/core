#!/usr/bin/env bash
# CORE-5292: script/ram-tmp-exec.sh — the GOFLAGS it prints, what it leaves alone, each fallback to
# the disk, and (on Linux, where a private mount is allowed) the RAM folder itself.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/ram-tmp-exec-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

fail() {
  echo "ram-tmp-exec_test: $*" >&2
  exit 1
}
equal() { # equal WHAT WANT GOT
  [ "$2" = "$3" ] || fail "$1: want '$2', got '$3'"
}

unset BEAMFALL_RAM_TMP BEAMFALL_RAM_TMP_DIR RAM_TMP_SIZE_MIB RAM_TMP_MIN_FREE_MIB GOTMPDIR
export TMPDIR="$TMP"
wrapper="$ROOT/script/ram-tmp-exec.sh"

# Stubs: go prints STUB_GOFLAGS, uname prints STUB_OS.
mkdir "$TMP/bin" "$TMP/linux"
printf '#!/bin/sh\necho "${STUB_GOFLAGS:-}"\n' > "$TMP/bin/go"
printf '#!/bin/sh\necho "$STUB_OS"\n' > "$TMP/bin/uname"
chmod +x "$TMP/bin/go" "$TMP/bin/uname"
goflags() { # goflags OS CURRENT_FLAGS
  STUB_OS="$1" STUB_GOFLAGS="$2" PATH="$TMP/bin:$PATH" "$wrapper" --goflags
}
equal "no flags" "-exec=$wrapper" "$(goflags Linux '')"
equal "keeps flags" "-p=4 -exec=$wrapper" "$(goflags Linux '-p=4')"
equal "keeps a caller's -exec" "-exec=/x/confine" "$(goflags Linux '-exec=/x/confine')"
equal "keeps a quoted -exec" '"-exec=/x/confine a"' "$(goflags Linux '"-exec=/x/confine a"')"
equal "off Linux" "-p=4" "$(goflags Darwin '-p=4')"

# The gate sets GOFLAGS for its Go test steps only, and puts back what was there, set or not.
gate_goflags() { # gate_goflags OS: GOFLAGS during and after the Go test steps
  # shellcheck disable=SC2016 # expands in the inner shell
  (cd "$ROOT" && STUB_OS="$1" PATH="$TMP/bin:$PATH" bash -euc '
    eval "$(awk "/^go_tests_in_ram_tmp\\(\\)/,/^}/" tools/gate/gate.sh)"
    go_tests_in_ram_tmp on; during="${GOFLAGS-unset}"
    go_tests_in_ram_tmp off; echo "$during|${GOFLAGS-unset}"')
}
equal "gate, GOFLAGS unset" "-exec=$wrapper|unset" "$(unset GOFLAGS; gate_goflags Linux)"
equal "gate, GOFLAGS set" "-p=4 -exec=$wrapper|-p=4" "$(export GOFLAGS=-p=4 STUB_GOFLAGS=-p=4; gate_goflags Linux)"
equal "gate off Linux" "unset|unset" "$(unset GOFLAGS; gate_goflags Darwin)"

# The "test binary" reports its temp folder, or runs the shell command it is given.
bin="$TMP/probe.test"
cat > "$bin" <<'PROBE'
#!/usr/bin/env bash
if [ $# -gt 0 ]; then eval "$1"; else echo "$TMPDIR"; fi
PROBE
chmod +x "$bin"
cp "$bin" "$TMP/program"

equal "go run program" "$TMP" "$("$wrapper" "$TMP/program" 2>&1)"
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

# A PATH without the mount tools.
for tool in bash env awk id mkdir touch cat dirname basename uname; do
  ln -s "$(command -v "$tool")" "$TMP/linux/$tool"
done
fallback "unshare is not installed" PATH="$TMP/linux"

if [ "$(uname -s)" != Linux ]; then
  echo "ram-tmp-exec_test: PASS (the mount itself needs Linux)"
  exit 0
fi
fallback "of memory available" RAM_TMP_MIN_FREE_MIB=999999999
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
  echo "ram-tmp-exec_test: PASS (this host allows no private mount, so tests stay on disk)"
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
equal "RAM folder" "$dir $dir tmpfs" "$("$wrapper" "$bin" 'echo "$TMPDIR $GOTMPDIR $(stat -f -c %T "$TMPDIR")"')"
equal "nothing left outside" "" "$("$wrapper" "$bin" 'touch "$TMPDIR/left"'; ls -A "$dir")"
# Leftover capabilities would let tests bypass file permissions.
equal "capabilities" "0000000000000000" "$("$wrapper" "$bin" "awk '/^Cap/ { print \$2 }' /proc/self/status | sort -u")"
equal "file permissions hold" "denied" \
  "$("$wrapper" "$bin" 'mkdir -m 0 "$TMPDIR/shut"; ls "$TMPDIR/shut" > /dev/null 2>&1 || echo denied')"
status=0
"$wrapper" "$bin" 'exit 7' || status=$?
equal "exit status in the RAM folder" 7 "$status"
# go signals the pid it started, so the test must still have it.
"$wrapper" "$bin" 'echo $$ > "'"$TMP"'/pid"; exec sleep 30' &
started=$!
for _ in $(seq 100); do [ -s "$TMP/pid" ] && break; sleep 0.05; done
equal "pid" "$started" "$(cat "$TMP/pid")"
kill "$started"
wait "$started" 2> /dev/null || true
echo "ram-tmp-exec_test: PASS"
