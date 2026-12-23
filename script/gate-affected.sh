#!/usr/bin/env bash
# CORE-0944: `make gate-affected` — the iteration tier between `go test` on one
# package and the full `make gate`. It runs `corvint test --base` (only the Go
# packages and declared language commands the change can reach; any fallback
# condition prints `corvint-test: FALLBACK <reason>` and runs the full suite),
# then `make gate-preflight` for the static/lint subset.
#
# A PASS here is NOT a merge signal: `make gate` on the exact head stays the
# merge gate. BASE defaults to the merge-base with origin/main (local main when
# there is no origin/main); uncommitted changes are part of the plan.
#
# The plan is computed once with --dry-run and the run is bound to it with
# --manifest, so what ran is what was planned. When that plan already ran
# `make gate-preflight` (a declared language in .corvint/
# test-commands.json maps to it), it is not run a second time.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

base_request="${1:-}"
if [ -z "$base_request" ]; then
  # CORE-1299: prefer origin/main; the shared checkout's local main lags it
  # because lanes land by PR, and a stale base over-selects packages.
  main_ref=origin/main
  git rev-parse --verify --quiet "$main_ref^{commit}" > /dev/null || main_ref=main
  base_request="$(git merge-base "$main_ref" HEAD)" || {
    echo "gate-affected: no merge-base with $main_ref; pass BASE=<commit>" >&2
    exit 2
  }
fi
case "$base_request" in
  -*) echo "gate-affected: BASE must be a commit, not an option: $base_request" >&2; exit 2 ;;
esac
base="$(git rev-parse --verify --quiet "$base_request^{commit}")" || {
  echo "gate-affected: BASE does not name a commit: $base_request" >&2
  exit 2
}
corvint="${CORVINT:-corvint}"
command -v "$corvint" > /dev/null || {
  echo "gate-affected: $corvint not found on PATH (set CORVINT=<path>)" >&2
  exit 2
}
echo "gate-affected: base $base ($base_request)"

work="$(mktemp -d "${TMPDIR:-/tmp}/gate-affected.XXXXXX")"
child=""
prior_job=""
# A signal trap that returns lets the shell resume, so each signal exits with
# 128+N; EXIT cleans up. corvint kills its own process groups on the signal.
# CORE-4889: a signal can land after the run forks but before child=$! records
# it. There child is "pending"; a $! that moved past the value recorded before
# the fork names the new corvint. If $! has not moved, the fork has not happened
# and exiting here prevents it.
interrupt() {
  trap - "$1"
  if [ "$child" = pending ]; then
    child=""
    set +u # $! is unbound under set -u until the first job (and bash 3.2 rejects ${!:-})
    [ "$!" = "$prior_job" ] || child="$!"
  fi
  if [ -n "$child" ]; then
    # A non-interactive shell starts background jobs with INT ignored, so a
    # child that does not reset it (the test stub; corvint itself does) never
    # sees a forwarded INT. Ctrl-C therefore forwards TERM, which corvint
    # handles the same way.
    fwd="$1"
    [ "$fwd" != INT ] || fwd=TERM
    # A signal that reaches the child before it has exec'd corvint is lost, so
    # resend until it exits (a zombie, or gone). corvint's handler takes the
    # first signal it sees and absorbs repeats until the run is torn down.
    while kill -s "$fwd" "$child" 2> /dev/null; do
      case "$(ps -o stat= -p "$child" 2> /dev/null)" in Z* | "") break ;; esac
      sleep 0.2
    done
    wait "$child" 2> /dev/null || true
  fi
  exit "$2"
}
trap 'rm -rf "$work"' EXIT
trap 'interrupt HUP 129' HUP
trap 'interrupt INT 130' INT
trap 'interrupt TERM 143' TERM

# Planning is quick and has no side effects; run it in the foreground.
"$corvint" test --base "$base" --dry-run --summary --manifest "$work/manifest.json"

status=0
set +u # see interrupt
prior_job="$!"
set -u
child=pending
"$corvint" test --base "$base" --manifest "$work/manifest.json" &
# Test-only: GATE_AFFECTED_TEST_SIGNAL_AFTER_FORK=SIG signals this script between
# the fork and the pid capture (CORE-4889).
if [ -n "${GATE_AFFECTED_TEST_SIGNAL_AFTER_FORK:-}" ]; then
  kill -s "$GATE_AFFECTED_TEST_SIGNAL_AFTER_FORK" "$$" || true
fi
child=$!
wait "$child" || status=$?
child=""
if [ "$status" -ne 0 ]; then
  echo "gate-affected: corvint test exited $status; gate-preflight not run" >&2
  exit "$status"
fi

preflight_ran="$(python3 - "$work/manifest.json" .corvint/test-commands.json <<'PY'
import json, sys
manifest = json.load(open(sys.argv[1]))
languages = json.load(open(sys.argv[2])).get("languages", {})
preflight = {f"declared:{lang}" for lang, argv in languages.items() if argv == ["make", "gate-preflight"]}
ran = sorted(preflight & {unit.get("unit") for unit in manifest.get("units", [])})
print(ran[0] if ran else "")
PY
)"
if [ -n "$preflight_ran" ]; then
  echo "gate-affected: PASS (gate-preflight already ran as $preflight_ran; not a merge gate — run make gate)"
  exit 0
fi
echo "gate-affected: corvint test PASS; running gate-preflight (not a merge gate — run make gate)"
rm -rf "$work"
trap - EXIT HUP INT TERM
exec make gate-preflight
