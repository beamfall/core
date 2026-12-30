#!/usr/bin/env bash
# ram-tmp-exec.sh — run each Go test binary with its own RAM temp folder (Linux only).
#
#   GOFLAGS="$(script/ram-tmp-exec.sh --goflags)" go test ./internal/store
#
# SQLite flushes to disk on every commit (the store's `PRAGMA synchronous = FULL`), and on Linux
# those flushes are most of the store, graph, app and server test time. On a tmpfs they cost
# nothing, with the store unchanged.
#
#   --goflags     print the current GOFLAGS plus `-exec=<this script>`; unchanged off Linux or
#                 when GOFLAGS already has an -exec
#   BINARY ARG... what `go test -exec` calls: run BINARY with TMPDIR and GOTMPDIR on a tmpfs
#
# The tmpfs is mounted in a private user and mount namespace, so nothing outside the test sees it
# and the kernel frees it when the test ends. It sits at an ordinary path because Core refuses
# paths under /dev (so not /dev/shm) and treats /mnt as a media root. All capabilities are dropped
# before the test starts: a test that keeps them bypasses file permissions and fails.
#
# The test uses the disk as before, with a note on stderr, when the tools or the mount are missing
# or less than RAM_TMP_MIN_FREE_MIB (default 8192) is available. RAM_TMP_SIZE_MIB (default 4096)
# caps one test binary's folder. BEAMFALL_RAM_TMP=0 turns this off.
set -uo pipefail

if [ "${1:-}" = --goflags ]; then
  flags=$(go env GOFLAGS) || exit $?
  # A GOFLAGS entry may be quoted: "-exec=/path arg".
  case " $flags" in *[[:space:]\"\']-exec=* | *[[:space:]\"\']--exec=*) echo "$flags"; exit 0 ;; esac
  [ "$(uname -s)" = Linux ] || { echo "$flags"; exit 0; }
  self=$(cd "$(dirname "$0")" && pwd)/$(basename "$0")
  # GOFLAGS and -exec both split on spaces, so such a path cannot be passed through.
  case $self in *[[:space:]]*) echo "$flags"; exit 0 ;; esac
  echo "${flags:+$flags }-exec=$self"
  exit 0
fi
[ $# -gt 0 ] || { sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

on_disk() { # on_disk REASON COMMAND...
  echo "ram-tmp-exec: temp files on disk: $1" >&2
  shift
  exec "$@"
}

# `go run` also uses -exec: leave its programs alone. A test that runs `go test` itself is already
# inside the RAM folder.
case $1 in *.test) ;; *) exec "$@" ;; esac
if [ "${BEAMFALL_RAM_TMP:-1}" = 0 ] || [ -n "${BEAMFALL_RAM_TMP_DIR:-}" ]; then exec "$@"; fi

size=${RAM_TMP_SIZE_MIB:-4096}
min_free=${RAM_TMP_MIN_FREE_MIB:-8192}
case $size$min_free in *[!0-9]*) echo "ram-tmp-exec: RAM_TMP_SIZE_MIB and RAM_TMP_MIN_FREE_MIB must be whole numbers" >&2; exit 2 ;; esac
for tool in unshare setpriv mount; do
  command -v "$tool" >/dev/null 2>&1 || on_disk "$tool is not installed" "$@"
done
free=$(awk '/^MemAvailable:/ { print int($2 / 1024) }' /proc/meminfo 2>/dev/null)
[ "${free:-0}" -ge "$min_free" ] || on_disk "${free:-unknown} MiB of memory available, need $min_free" "$@"

# One empty mount point per user, shared by every run because each mounts over it privately. It
# is never removed: removing it would detach the mount of a test that is still running. The touch
# keeps the system's cleanup of old temp files away from it.
dir=${TMPDIR:-/tmp}
dir=${dir%/}/bf-ram-$(id -u)
mkdir -m 700 "$dir" 2>/dev/null
if [ ! -d "$dir" ] || [ -L "$dir" ] || [ ! -O "$dir" ] || ! touch "$dir"; then
  on_disk "cannot use $dir" "$@"
fi

# exec all the way down: go signals the process it started, so the test must keep that pid. The
# mount can still fail after the check below passed (out of memory, say); the test then runs on disk,
# with the capabilities dropped all the same.
in_ram() { # in_ram COMMAND...
  exec unshare --user --map-current-user --keep-caps --mount sh -c '
    size=$1 dir=$2
    shift 2
    if mount -t tmpfs -o "size=${size}m,mode=700" tmpfs "$dir"; then
      export TMPDIR="$dir" GOTMPDIR="$dir" BEAMFALL_RAM_TMP_DIR="$dir"
    else
      echo "ram-tmp-exec: temp files on disk: the private tmpfs mount failed" >&2
    fi
    exec setpriv --ambient-caps=-all --inh-caps=-all --bounding-set=-all "$@"' sh "$size" "$dir" "$@"
}
# shellcheck disable=SC2016 # expands inside the namespace
(in_ram sh -c '[ -n "${BEAMFALL_RAM_TMP_DIR:-}" ]') 2>/dev/null || on_disk "cannot mount a private tmpfs" "$@"
in_ram "$@"
