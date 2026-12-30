#!/usr/bin/env bash
# ram-tmp.sh — run a command with its temp folder in RAM (Linux only; elsewhere it just runs it).
#
#   script/ram-tmp.sh go test ./internal/store
#
# SQLite flushes to disk on every commit (the store's `PRAGMA synchronous = FULL`), and on Linux
# those flushes are most of the store, graph, app and server test time. On a tmpfs they cost
# nothing, with the store unchanged.
#
# The tmpfs is mounted in a private user and mount namespace, so nothing outside the command sees
# it and the kernel frees it when the command ends. It sits at an ordinary path because Core refuses
# paths under /dev (so not /dev/shm) and treats /mnt as a media root. All capabilities are dropped
# before the command starts: a test that keeps them bypasses file permissions and fails.
#
# Put it around the whole `go` command. As a `go test -exec` wrapper it would turn Go's test cache
# off. Go's build folder stays on disk, so linking does not use the RAM. The go command and
# testing's t.TempDir both read GOTMPDIR from the environment, but only the go command also reads it
# from its GOENV file, so the disk folder is set there, in a copy that keeps the user's settings.
#
# The command uses the disk as before, with a note on stderr, when it runs as root, the tools or the
# mount are missing, or less than RAM_TMP_MIN_FREE_MIB (default 8192) is available.
# RAM_TMP_SIZE_MIB (default 4096) caps the folder. BEAMFALL_RAM_TMP=0 turns this off.
set -uo pipefail
[ $# -gt 0 ] || { sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

on_disk() { # on_disk REASON COMMAND...
  echo "ram-tmp: temp files on disk: $1" >&2
  shift
  exec "$@"
}

[ "$(uname -s)" = Linux ] || exec "$@"
# A nested call is already in the RAM folder.
if [ "${BEAMFALL_RAM_TMP:-1}" = 0 ] || [ -n "${BEAMFALL_RAM_TMP_DIR:-}" ]; then exec "$@"; fi

size=${RAM_TMP_SIZE_MIB:-4096}
min_free=${RAM_TMP_MIN_FREE_MIB:-8192}
case $size$min_free in *[!0-9]*) echo "ram-tmp: RAM_TMP_SIZE_MIB and RAM_TMP_MIN_FREE_MIB must be whole numbers" >&2; exit 2 ;; esac
[ "$size" -gt 0 ] || { echo "ram-tmp: RAM_TMP_SIZE_MIB must be above 0 (tmpfs reads 0 as unlimited)" >&2; exit 2; }
# Root's tests switch to other users, which the namespace does not map.
[ "$(id -u)" != 0 ] || on_disk "running as root" "$@"
for tool in unshare setpriv mount; do
  command -v "$tool" >/dev/null 2>&1 || on_disk "$tool is not installed" "$@"
done
free=$(awk '/^MemAvailable:/ { print int($2 / 1024) }' /proc/meminfo 2>/dev/null)
[ "${free:-0}" -ge "$min_free" ] || on_disk "${free:-unknown} MiB of memory available, need $min_free" "$@"

# One empty mount point per user, shared by every run because each mounts over it privately. The
# fixed path also lets Go reuse cached test results, which depend on TMPDIR. It is never removed:
# removing it would detach the mount of a run in progress. The touch keeps the system's cleanup of
# old temp files away from it.
disk=${TMPDIR:-/tmp}
dir=${disk%/}/bf-ram-$(id -u)
goenv=$(go env GOENV 2>/dev/null)
build=$(go env GOTMPDIR 2>/dev/null)
mkdir -m 700 "$dir" 2>/dev/null
if [ ! -d "$dir" ] || [ -L "$dir" ] || [ ! -O "$dir" ] || ! touch "$dir"; then
  on_disk "cannot use $dir" "$@"
fi

# exec all the way down, so the caller's signals reach the command. The mount can still fail after
# the check below passed (out of memory, say); the command then runs on disk, with the capabilities
# dropped all the same.
in_ram() { # in_ram COMMAND...
  exec unshare --user --map-current-user --keep-caps --mount sh -c '
    size=$1 dir=$2 build=$3 goenv=$4
    shift 4
    if mount -t tmpfs -o "size=${size}m,mode=700" tmpfs "$dir"; then
      { cat "$goenv" 2>/dev/null; printf "\nGOTMPDIR=%s\n" "$build"; } > "$dir/go-env"
      unset GOTMPDIR
      export GOENV="$dir/go-env" TMPDIR="$dir" BEAMFALL_RAM_TMP_DIR="$dir"
    else
      echo "ram-tmp: temp files on disk: the private tmpfs mount failed" >&2
    fi
    exec setpriv --ambient-caps=-all --inh-caps=-all --bounding-set=-all "$@"' sh "$size" "$dir" "${build:-$disk}" "$goenv" "$@"
}
# shellcheck disable=SC2016 # expands inside the namespace
(in_ram sh -c '[ -n "${BEAMFALL_RAM_TMP_DIR:-}" ]') 2>/dev/null || on_disk "cannot mount a private tmpfs" "$@"
in_ram "$@"
