#!/usr/bin/env bash
# Check that .corvint/test-read-scopes.json is true. Corvint skips a declared
# package unless a change reaches it or a path it declares, so a wrong entry
# hides a test from `make gate-affected`. `make gate` still runs every package.
#
#   CORVINT_SRC=<corvint checkout> script/test-read-scopes.sh [package-dir...]
#
# 1. Corvint's static check, on any OS: no declared test names an undeclared path.
# 2. On Linux with Landlock: each package (default: all declared) runs normally and
#    confined to its declared reads, and every test must have the same outcome.
# Declare a package before naming it here; an undeclared one is refused.
# A test that skips for want of a file can match in both runs: read the skips
# listed at the end before declaring its package.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src="$(cd "${CORVINT_SRC:?set CORVINT_SRC to a checkout of github.com/beamfall/corvint}" && pwd)"
cd "$ROOT"
export GOWORK=off
# Landlock grants whole directories, so tests cannot use a temporary directory that
# contains the checkout: every confined test would fail there.
tmp="$(cd "${TMPDIR:-/tmp}" && pwd -P)"
if [ "$(uname -s)" = Linux ]; then
  case "$(pwd -P)/" in
    "${tmp%/}"/*)
      echo "test-read-scopes: TMPDIR $tmp contains this checkout; set another TMPDIR" >&2
      exit 2
      ;;
  esac
fi
work="$(mktemp -d "$tmp/test-read-scopes.XXXXXX")"
pids=()
# Each suite leads its own process group, so this also stops its test binaries.
cleanup() {
  local pid
  for pid in ${pids[@]+"${pids[@]}"}; do
    kill -KILL -- "-$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# An undeclared package would run unconfined and pass falsely.
python3 - "$@" > "$work/packages" <<'PY'
import json
import sys

declared = json.load(open(".corvint/test-read-scopes.json", encoding="utf-8"))["packages"]
packages = [p.removeprefix("./").rstrip("/") for p in sys.argv[1:]] or list(declared)
unknown = [p for p in packages if p not in declared]
if unknown:
    print("test-read-scopes: not declared:", *unknown, file=sys.stderr)
    sys.exit(2)
print(*dict.fromkeys(packages), sep="\n")
PY

(cd "$src" && go build -o "$work/check" ./tools/test-read-scopes-check)
"$work/check"

if [ "$(uname -s)" != Linux ]; then
  echo "test-read-scopes: static check passed; the confined run needs Linux" >&2
  exit 0
fi
(cd "$src" && go build -o "$work/confine" ./.github/testconfine/cmd)
"$work/confine" -probe

mapfile -t packages < "$work/packages"
setsid go test -count=1 -json "${packages[@]/#/./}" > "$work/normal" &
pids+=("$!")
CORVINT_CONFINE_ROOT="$ROOT" setsid go test -count=1 -json -exec "$work/confine" "${packages[@]/#/./}" > "$work/confined" &
pids+=("$!")
# A failing test exits non-zero; the comparison below reports it by name.
wait "${pids[0]}" || true
wait "${pids[1]}" || true
pids=()

python3 - "$work/normal" "$work/confined" "${#packages[@]}" <<'PY'
import json
import sys


def outcomes(path):
    found = {}
    for line in open(path, encoding="utf-8"):
        event = json.loads(line)
        if event.get("Action") in ("pass", "fail", "skip") and "Package" in event:
            found[event["Package"], event.get("Test", "")] = event["Action"]
    return found


normal, confined = outcomes(sys.argv[1]), outcomes(sys.argv[2])
bad = sorted(k for k in normal.keys() | confined.keys()
             if normal.get(k) != confined.get(k) or normal.get(k) == "fail")
for key in bad:
    print("DIFFERS" if normal.get(key) != confined.get(key) else "FAILS", *key,
          f"normal={normal.get(key)} confined={confined.get(key)}")
for key in sorted(k for k, v in normal.items() if v == "skip"):
    print("SKIPS", *key)
seen = len({package for package, test in normal if not test})
if seen != int(sys.argv[3]):
    sys.exit(f"test-read-scopes: {seen} of {sys.argv[3]} packages reported a result")
if bad:
    sys.exit("test-read-scopes: declare the missing path or remove the package")
print(f"test-read-scopes: {seen} packages, {len(normal)} outcomes, identical confined")
PY
