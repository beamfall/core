#!/usr/bin/env bash
# Scope-detection selftest: narrow only on a proven immutable revision range;
# invalid ranges fail open so scoped lanes cannot silently skip.
set -euo pipefail

# Keep ordinary diff-scoping assertions deterministic inside release CI; the
# release-mode cases below opt in explicitly.
export GATE_MODE=normal GITHUB_WORKFLOW=
unset RACE_SHORT_ORDINARY_TIMEOUT RACE_SHORT_ORDINARY_P

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/gate-scope.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
TMP="$(cd "$TMP" && pwd)"
# Keep child scratch under the parent cleanup even on worker cancellation.
export TMPDIR="$TMP" GOTMPDIR="$TMP"
fail() { echo "gate_scope_test FAIL: $*" >&2; exit 1; }

# Extract the functions under test from gate.sh verbatim.
FUNCS="$TMP/funcs.sh"
awk '/^gate_release_mode\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" > "$FUNCS"
awk '/^gate_main_ref\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^changed_paths\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^configure_race_short_scope\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^scope_matches\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^run_scoped_step\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^docker_daemon_available\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^run_docker_step\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^macos_host\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^run_macos_step\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^run_compose_step\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^tonemap_docker_precondition\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
awk '/^feature_coverage_ratchet\(\)/,/^\}/' "$ROOT/tools/gate/gate.sh" >> "$FUNCS"
grep -q 'gate_release_mode()' "$FUNCS" && grep -q 'changed_paths()' "$FUNCS" \
  && grep -q 'configure_race_short_scope()' "$FUNCS" && grep -q 'scope_matches()' "$FUNCS" \
  && grep -q 'run_scoped_step()' "$FUNCS" && grep -q 'run_docker_step()' "$FUNCS" \
  && grep -q 'macos_host()' "$FUNCS" && grep -q 'run_macos_step()' "$FUNCS" \
  && grep -q 'run_compose_step()' "$FUNCS" \
  && grep -q 'docker_daemon_available()' "$FUNCS" && grep -q 'tonemap_docker_precondition()' "$FUNCS" \
  && grep -q 'feature_coverage_ratchet()' "$FUNCS" \
  || { echo "gate_scope_test: could not extract functions from gate.sh" >&2; exit 1; }
grep -Fq 'run_scoped_step "support script tests" script ' "$ROOT/tools/gate/gate.sh" \
  && grep -Fq 'python3 script/check_contract_registry_test.py' "$ROOT/tools/gate/gate.sh" \
  || { echo "gate_scope_test: required checker missing from script suite" >&2; exit 1; }
grep -Fq 'run_scoped_step "ADR-0122 cross-repo wire conformance" contract make crossrepo-conformance' "$ROOT/tools/gate/gate.sh" \
  || { echo "gate_scope_test: cross-repo contract lane missing from required gate" >&2; exit 1; }
grep -Fq 'run_macos_step "web UI E2E smoke (pre-gate)" webe2e make web-ui-e2e-smoke' "$ROOT/tools/gate/gate.sh" \
  || { echo "gate_scope_test: the web UI E2E smoke step must use webe2e scope and the CORE-1039 macOS skip contract" >&2; exit 1; }
grep -Fq 'run_docker_step "pinned FFmpeg tone-map conformance" tonemap make ffmpeg-tonemap-conforming' "$ROOT/tools/gate/gate.sh" \
  || { echo "gate_scope_test: the FFmpeg tone-map step must use the CORE-0947 Docker skip contract" >&2; exit 1; }
# CORE-0977: the browser smoke rebuilds its own web/server inputs, so a second
# pass on the same head only repeats ~3-4 min of identical work. Exactly one.
smoke_steps="$(grep -Ec '^[[:space:]]*run[a-z_]*step .*make web-ui-e2e-smoke([[:space:]]|$)' "$ROOT/tools/gate/gate.sh" || true)"
[[ "$smoke_steps" == "1" ]] \
  || { echo "gate_scope_test: gate.sh must run web-ui-e2e-smoke exactly once (found $smoke_steps)" >&2; exit 1; }

# CORE-4736: the feature-coverage ratchet reads sibling checkouts, so it must run
# before the multi-minute smoke and diagnose a missing sibling first.
ratchet_line="$(grep -n '^[[:space:]]*run_step "feature-coverage ratchet"' "$ROOT/tools/gate/gate.sh" | head -1 | cut -d: -f1)"
smoke_line="$(grep -n '^[[:space:]]*run_macos_step "web UI E2E smoke (pre-gate)"' "$ROOT/tools/gate/gate.sh" | head -1 | cut -d: -f1)"
[[ -n "$ratchet_line" && -n "$smoke_line" && "$ratchet_line" -lt "$smoke_line" ]] \
  || { echo "gate_scope_test: the feature-coverage ratchet must run before the web UI E2E smoke (ratchet=${ratchet_line:-none} smoke=${smoke_line:-none})" >&2; exit 1; }

# CORE-4787: ALLOW_MISSING_NATIVE_REPOS=1 passes -allow-missing-repos to the
# ratchet outside release mode, never otherwise, and release mode refuses it.
ratchet_args() {  # <ALLOW_MISSING_NATIVE_REPOS> <GATE_MODE> -> featurecheck argv, or exit status
  (
    # shellcheck source=/dev/null
    source "$FUNCS"
    go() { shift 2; printf '%s\n' "$*"; }
    ALLOW_MISSING_NATIVE_REPOS="$1" GATE_MODE="$2" GITHUB_WORKFLOW= feature_coverage_ratchet 2>/dev/null
  ) || echo "status=$?"
}
[[ "$(ratchet_args 1 normal)" == *" -allow-missing-repos" ]] \
  || fail "ALLOW_MISSING_NATIVE_REPOS=1 must pass -allow-missing-repos to the ratchet"
[[ "$(ratchet_args 0 normal)" != *allow-missing-repos* ]] \
  || fail "the ratchet must stay strict without ALLOW_MISSING_NATIVE_REPOS=1"
[[ "$(ratchet_args 1 release)" == "status=1" ]] \
  || fail "release mode must refuse ALLOW_MISSING_NATIVE_REPOS=1 for the ratchet"

# --- GATE-PREFLIGHT-1: the cheap fail-fast lane ------------------------------
#
# `make gate-preflight` exists to return a verdict in minutes instead of paying
# the gate's compile/coverage/race tail first. That is only worth trusting if
# three things hold, and each is asserted below rather than assumed:
#   1. membership is complete — every full-gate step is included by default,
#      with only the explicitly expensive/non-lint inventory excluded;
#   2. each member runs the SAME command the full gate runs for that step, so a
#      green preflight is evidence about the gate and not about a divergent
#      copy of it;
#   3. a red member aborts the lane non-zero — a preflight that cannot fail
#      would be worse than none.

PREFLIGHT_MANIFEST="$TMP/preflight-manifest"
python3 - "$ROOT/tools/gate/gate.sh" "$PREFLIGHT_MANIFEST" <<'PY'
from pathlib import Path
import sys

gate_path, manifest_path = sys.argv[1:]
text = Path(gate_path).read_text()

opener = "run_gate_preflight_steps() {\n"
if opener not in text:
    raise SystemExit("gate_scope_test: run_gate_preflight_steps is missing from gate.sh")
body_start = text.index(opener) + len(opener)
body_end = text.index("\n}\n", body_start)
body = text[body_start:body_end]
rest_of_gate = text[:text.index(opener)] + text[body_end:]

members = []
for line in body.splitlines():
    line = line.strip()
    if not line or line.startswith("#"):
        continue
    for prefix, scoped in (("preflight_scoped_step ", True), ("preflight_step ", False)):
        if line.startswith(prefix):
            tail = line[len(prefix):]
            if not tail.startswith('"'):
                raise SystemExit(f"gate_scope_test: preflight member has no quoted name: {line}")
            closing = tail.index('"', 1)
            name = tail[1:closing]
            command = tail[closing + 1:].strip()
            if scoped:
                # run_scoped_step takes the scope between the name and the command.
                command = command.split(" ", 1)[1]
            members.append((name, command))
            break
    else:
        raise SystemExit(f"gate_scope_test: unrecognised preflight lane statement: {line}")

# 1. Completeness-by-default. Derive the expected lane from the full gate's own
# inventory, then subtract only steps known to be compile-, test-, race-,
# coverage-, image-, or web-build lanes. A newly registered cheap step is
# therefore required in preflight unless this exclusion inventory is
# deliberately updated in the same change.
import re

patterns = (
    re.compile(r'^run_step "([^"$]+)" (.+)$'),
    re.compile(r'^run_scoped_step "([^"$]+)" \S+ (.+)$'),
    re.compile(r'^run_docker_step "([^"$]+)" \S+ (.+)$'),
    re.compile(r'^run_macos_step "([^"$]+)" \S+ (.+)$'),
    re.compile(r'^run_compose_step "([^"$]+)" (.+)$'),
    re.compile(r'^start_parallel_step \S+ "([^"$]+)" (.+)$'),
)
inventory = []
# CORE-0980: these steps are written twice, once in the serial order and once
# overlapped. Both forms must run the same command.
layouts = {name: [] for name in ("go test + line-coverage ratchet", "race-prove", "race-short")}
for line in rest_of_gate.splitlines():
    line = line.strip()
    if not line or line.startswith("#"):
        continue
    for pattern in patterns:
        match = pattern.match(line)
        if match:
            name, command = match.groups()
            if name in layouts:
                layouts[name].append((line.split()[0], command))
                if len(layouts[name]) > 1:
                    break
            inventory.append((name, command))
            break

for name, forms in layouts.items():
    if sorted(form for form, _ in forms) != ["run_step", "start_parallel_step"]:
        raise SystemExit(f"gate_scope_test: {name!r} needs one serial and one overlapped form: {forms!r}")
    if len({command for _, command in forms}) != 1:
        raise SystemExit(f"gate_scope_test: {name!r} runs different commands per layout: {forms!r}")

inventory_names = [name for name, _ in inventory]
if len(inventory_names) != len(set(inventory_names)):
    raise SystemExit("gate_scope_test: full gate inventory has duplicate step names")

excluded = {
    "runtime image buildability",
    "web app build",
    "go build",
    "fuzz",
    "capability manifest",
    "go vet",
    "go test -tags beamfall_appstore conformance capabilities graph",
    "ADR-0122 cross-repo wire conformance",
    "go test + line-coverage ratchet",
    "playback transcode latency budgets",
    "pinned FFmpeg tone-map conformance",
    "Live TV Dev tagged tests",
    "race-prove",
    "race-short",
    "certification demo server test",
    "certification demo server smoke test",
    "web UI E2E smoke (pre-gate)",
    "web app typecheck + tests",
}
stale_exclusions = excluded - set(inventory_names)
if stale_exclusions:
    raise SystemExit(
        f"gate_scope_test: preflight exclusion is not in the full gate: "
        f"{sorted(stale_exclusions)!r}"
    )

expected = [name for name, _ in inventory if name not in excluded]
names = [name for name, _ in members]
if names != expected:
    missing = [name for name in expected if name not in names]
    extra = [name for name in names if name not in expected]
    raise SystemExit(
        f"preflight lane does not match qualifying full-gate inventory: "
        f"missing={missing!r}, extra={extra!r}"
    )

# 2. Every member must be registered in the full gate under the same step name
# AND end in the same command, so the two can never drift apart silently.
gate_lines = [
    line.strip()
    for line in rest_of_gate.splitlines()
    if line.strip() and not line.lstrip().startswith("#")
]
for name, command in members:
    quoted = f'"{name}"'
    matches = [
        line for line in gate_lines if quoted in line and line.endswith(command)
    ]
    if len(matches) != 1:
        raise SystemExit(
            f"preflight member is not registered exactly once in the full gate "
            f"with the same command: {name!r} -> {command!r} ({len(matches)} matches)"
        )

Path(manifest_path).write_text("".join(f"{name}\n" for name in names))
PY

# 3. Planted-red proof. The lane is extracted verbatim and driven with recording
# stubs, so the assertion is about this gate's own wiring rather than a
# paraphrase of it: green when every member passes, and non-zero at the FIRST
# red member (with no later member reached) when any one of them fails.
PREFLIGHT_HARNESS="$TMP/preflight-harness.sh"
{
  echo '#!/usr/bin/env bash'
  echo 'set -euo pipefail'
  grep -E '^preflight(_scoped)?_step\(\) \{' "$ROOT/tools/gate/gate.sh"
  awk '/^run_gate_preflight_steps\(\) \{/,/^\}/' "$ROOT/tools/gate/gate.sh"
  cat <<'STUB'
run_step() {
  printf '%s\n' "$1" >>"$PREFLIGHT_LOG"
  [ "$1" != "${PREFLIGHT_FAIL:-}" ] || return 7
}
run_scoped_step() {
  printf '%s\n' "$1" >>"$PREFLIGHT_LOG"
  [ "$1" != "${PREFLIGHT_FAIL:-}" ] || return 7
}
run_gate_preflight_steps
STUB
} >"$PREFLIGHT_HARNESS"
chmod +x "$PREFLIGHT_HARNESS"
grep -q 'run_gate_preflight_steps() {' "$PREFLIGHT_HARNESS" \
  && grep -q 'preflight_step() {' "$PREFLIGHT_HARNESS" \
  || fail "could not extract the preflight lane from gate.sh"

PREFLIGHT_LOG="$TMP/preflight.log"
export PREFLIGHT_LOG
: >"$PREFLIGHT_LOG"
"$PREFLIGHT_HARNESS" || fail "preflight lane did not complete with every member green"
cmp -s "$PREFLIGHT_MANIFEST" "$PREFLIGHT_LOG" \
  || fail "preflight lane executed a different member set than it declares"

while IFS= read -r member; do
  : >"$PREFLIGHT_LOG"
  if PREFLIGHT_FAIL="$member" "$PREFLIGHT_HARNESS"; then
    fail "preflight lane stayed green with a red member: $member"
  fi
  [ "$(tail -n 1 "$PREFLIGHT_LOG")" = "$member" ] \
    || fail "preflight lane continued past its red member: $member"
done <"$PREFLIGHT_MANIFEST"
unset PREFLIGHT_LOG

# --- GATE-RACE-SCOPE-1: race-short package closure -------------------------
# Exercise the real discovery script in a tiny module while replacing only the
# expensive `go test` execution with a recorder. `go list` remains real, so the
# assertions cover changed-package resolution and the reverse dependency graph.
# An outer worktree may export an absolute GOWORK; this fixture has its own go.mod.
export GOWORK=off
RACE_REPO="$TMP/race-repo"
mkdir -p "$RACE_REPO/script" "$RACE_REPO/internal/foo" \
  "$RACE_REPO/internal/app" "$RACE_REPO/internal/consumer" "$RACE_REPO/internal/embedder" \
  "$RACE_REPO/internal/graph" \
  "$RACE_REPO/internal/unrelated"
cp "$ROOT/script/race-test.sh" "$RACE_REPO/script/race-test.sh"
chmod +x "$RACE_REPO/script/race-test.sh"
cat >"$RACE_REPO/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
cat >"$RACE_REPO/internal/foo/foo.go" <<'EOF'
package foo

func Value() int { return 1 }
EOF
cat >"$RACE_REPO/internal/consumer/consumer.go" <<'EOF'
package consumer

import "github.com/beamfall/core/internal/foo"

func Value() int { return foo.Value() }
EOF
cat >"$RACE_REPO/internal/app/app.go" <<'EOF'
package app

import "github.com/beamfall/core/internal/foo"

func Value() int { return foo.Value() }
EOF
cat >"$RACE_REPO/internal/unrelated/unrelated.go" <<'EOF'
package unrelated

func Value() int { return 2 }
EOF
cat >"$RACE_REPO/internal/graph/graph.go" <<'EOF'
package graph

func Value() int { return 3 }
EOF
cat >"$RACE_REPO/internal/graph/graph_test.go" <<'EOF'
package graph

import (
	"os"
	"testing"
)

func TestGraphFixtureFailsOnRequest(t *testing.T) {
	if os.Getenv("GRAPH_FIXTURE_FAIL") == "1" {
		t.Fatal("requested failure")
	}
}

func TestGraphFixtureRuns(t *testing.T) {
	if Value() != 3 {
		t.Fatal("Value() != 3")
	}
}
EOF
cat >"$RACE_REPO/internal/embedder/embed.go" <<'EOF'
package embedder

import _ "embed"

//go:embed asset.txt
var asset string
EOF
printf 'base\n' >"$RACE_REPO/internal/embedder/asset.txt"
git -C "$RACE_REPO" init -qb main
git -C "$RACE_REPO" add .
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm base
RACE_BASE="$(git -C "$RACE_REPO" rev-parse HEAD)"
printf '\n// changed\n' >>"$RACE_REPO/internal/foo/foo.go"
git -C "$RACE_REPO" add internal/foo/foo.go
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm change-foo

RACE_SHIM="$TMP/race-shim"
mkdir -p "$RACE_SHIM"
REAL_GO="$(command -v go)"
cat >"$RACE_SHIM/go" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = test ]; then
  printf '%s\n' "\$*" >>"\$RACE_TEST_LOG"
  if [ "\${RACE_TEST_EXECUTE:-0}" != 1 ]; then
    exit 0
  fi
  # Reuse the gate's compiled dependencies, never a cached test result.
  # Record the exact discovery command above before forcing a fresh listing.
  if [ "\${2:-}\${4:-}" = "-race-list" ]; then
    "$REAL_GO" test -count=1 "\${@:2}" || exit \$?
    if [ -n "\${RACE_TEST_PHANTOM:-}" ]; then
      printf '%s\n' "\$RACE_TEST_PHANTOM"
    fi
    exit 0
  fi
  # A promoted shard can be killed before go test reports its package, and
  # can be counted against its siblings to observe the worker limit.
  case "\$*" in
    *" -json -run "*)
      if [ -n "\${RACE_TEST_KILL_SHARD:-}" ]; then
        case "\$*" in *"\$RACE_TEST_KILL_SHARD"*) exit 137 ;; esac
      fi
      if [ -n "\${RACE_TEST_ACTIVE_DIR:-}" ]; then
        : >"\$RACE_TEST_ACTIVE_DIR/active.\$\$"
        waited=0
        while :; do
          active="\$(find "\$RACE_TEST_ACTIVE_DIR" -name 'active.*' | wc -l | tr -d ' ')"
          printf '%s\n' "\$active" >>"\$RACE_TEST_ACTIVE_DIR/seen"
          if [ "\$active" -ge "\${RACE_TEST_AWAIT_ACTIVE:-1}" ] || [ "\$waited" -ge 300 ]; then
            break
          fi
          sleep 0.1
          waited=\$((waited + 1))
        done
        "$REAL_GO" "\$@"
        status=\$?
        rm -f "\$RACE_TEST_ACTIVE_DIR/active.\$\$"
        exit "\$status"
      fi
      ;;
  esac
fi
exec "$REAL_GO" "\$@"
EOF
chmod +x "$RACE_SHIM/go"

RACE_TEST_LOG="$TMP/race-test.log"
RACE_EVIDENCE="$TMP/race-evidence"
export RACE_TEST_LOG
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD script/race-test.sh short ) \
  >"$TMP/race-diff.out" 2>&1 || {
    cat "$TMP/race-diff.out" >&2
    fail "race-short diff scope failed"
  }
python3 - "$RACE_EVIDENCE/race-short-discovery.json" <<'PY'
import json
import sys

evidence = json.load(open(sys.argv[1], encoding="utf-8"))
expected_changed = ["github.com/beamfall/core/internal/foo"]
expected_closure = {
    "github.com/beamfall/core/internal/app",
    "github.com/beamfall/core/internal/foo",
    "github.com/beamfall/core/internal/consumer",
}
if evidence.get("scope") != "diff":
    raise SystemExit(f"gate_scope_test: race-short scope is not diff: {evidence!r}")
if evidence.get("changed_packages") != expected_changed:
    raise SystemExit(f"gate_scope_test: wrong changed packages: {evidence!r}")
if evidence.get("closure_size") != len(expected_closure):
    raise SystemExit(f"gate_scope_test: wrong closure size: {evidence!r}")
if set(evidence.get("closure_packages", [])) != expected_closure:
    raise SystemExit(f"gate_scope_test: wrong reverse-dependency closure: {evidence!r}")
PY
grep -Fq 'github.com/beamfall/core/internal/foo' "$RACE_TEST_LOG" \
  || fail "race-short omitted the changed package"
grep -Fq 'github.com/beamfall/core/internal/consumer' "$RACE_TEST_LOG" \
  || fail "race-short omitted a reverse dependency"
grep -Eq -- '-run .+ github.com/beamfall/core/internal/app' "$RACE_TEST_LOG" \
  || fail "race-short omitted internal/app from the focused hot-package slice"
if grep -Fq 'github.com/beamfall/core/internal/unrelated' "$RACE_TEST_LOG"; then
  fail "race-short included an unrelated package in diff scope"
fi

# A directly changed package normally excluded from the full-tree short tier is
# promoted to its complete -race -short suite in diff scope.
RACE_GRAPH_BASE="$(git -C "$RACE_REPO" rev-parse HEAD)"
printf '\n// changed graph\n' >>"$RACE_REPO/internal/graph/graph.go"
git -C "$RACE_REPO" add internal/graph/graph.go
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm change-graph

promoted_cases() {
set +m
trap 'exit 143' TERM
RACE_REPO="$TMP/promoted-repo"
RACE_TEST_LOG="$TMP/promoted.log"
RACE_EVIDENCE="$TMP/promoted-evidence"
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
    RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_JOBS=2 \
    script/race-test.sh short ) \
  >"$TMP/race-graph.out" 2>&1 || fail "race-short graph fixture failed"
PROMOTED_GRAPH_COMMAND='resolved promoted: go test -race -short -count=1 -p 1 -parallel 2 -test.timeout=3600s github.com/beamfall/core/internal/graph'
PROMOTED_GRAPH_ARGS='test -race -short -count=1 -p 1 -parallel 2 -test.timeout=3600s -json github.com/beamfall/core/internal/graph'
grep -Fqx "$PROMOTED_GRAPH_COMMAND" "$TMP/race-graph.out" \
  || fail "race-short did not isolate changed graph package under the promoted policy"
# The promoted suite is listed once and dealt into one go test process per
# shard; together the shards name every listed test exactly once.
PROMOTED_GRAPH_LIST='test -race -short -list .* github.com/beamfall/core/internal/graph'
PROMOTED_GRAPH_SHARD_PREFIX='test -race -short -count=1 -p 1 -parallel 2 -test.timeout=3600s -json -run '
if [ "$(wc -l <"$RACE_TEST_LOG" | tr -d ' ')" -ne 3 ] \
  || ! grep -Fqx "$PROMOTED_GRAPH_LIST" "$RACE_TEST_LOG" \
  || ! grep -Fqx "$PROMOTED_GRAPH_SHARD_PREFIX"'^(TestGraphFixtureFailsOnRequest)$ github.com/beamfall/core/internal/graph' "$RACE_TEST_LOG" \
  || ! grep -Fqx "$PROMOTED_GRAPH_SHARD_PREFIX"'^(TestGraphFixtureRuns)$ github.com/beamfall/core/internal/graph' "$RACE_TEST_LOG"; then
  cat "$RACE_TEST_LOG" >&2
  fail "race-short did not split the promoted graph suite into complete shards"
fi
grep -F '=== RUN   TestGraphFixtureFailsOnRequest' "$TMP/race-graph.out" \
  || fail "race-short did not execute every promoted graph test"
grep -Fq '"package": "github.com/beamfall/core/internal/graph", "status": "pass"' \
  "$RACE_EVIDENCE/race-short-packages.jsonl" \
  || fail "race-short did not record the sharded graph package as passed"
grep -F "$PROMOTED_GRAPH_COMMAND" "$TMP/race-graph.out"
grep -F '=== RUN   TestGraphFixtureRuns' "$TMP/race-graph.out" \
  || fail "race-short did not execute the graph fixture test"
if grep -Eq -- 'resolved (ordinary|focused):.*internal/graph|resolved promoted:.* -run ' \
  "$TMP/race-graph.out"; then
  fail "race-short weakened the changed graph package's full promoted suite"
fi

# A failed shard fails the phase and stays failed in the evidence even though
# a later shard of the same package passes.
: >"$RACE_TEST_LOG"
if ( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
    RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_JOBS=2 \
    GRAPH_FIXTURE_FAIL=1 script/race-test.sh short ) >"$TMP/race-graph-fail.out" 2>&1; then
  fail "race-short passed although a promoted shard failed"
fi
grep -Fq -- '--- PASS: TestGraphFixtureRuns' "$TMP/race-graph-fail.out" \
  || fail "race-short did not run the passing shard after the failing one"
grep -Fq '"package": "github.com/beamfall/core/internal/graph", "status": "fail"' \
  "$RACE_EVIDENCE/race-short-packages.jsonl" \
  || fail "a passing shard overwrote the failed graph package evidence"

# A shard killed before it reports its package still records the package as
# failed, although its sibling shard passes.
: >"$RACE_TEST_LOG"
if ( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
    RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_JOBS=2 \
    RACE_TEST_KILL_SHARD=TestGraphFixtureFailsOnRequest script/race-test.sh short ) \
    >"$TMP/race-graph-killed.out" 2>&1; then
  fail "race-short passed although a promoted shard was killed"
fi
grep -Fq -- '--- PASS: TestGraphFixtureRuns' "$TMP/race-graph-killed.out" \
  || fail "race-short did not run the sibling of the killed shard"
grep -Fq '"package": "github.com/beamfall/core/internal/graph", "status": "fail"' \
  "$RACE_EVIDENCE/race-short-packages.jsonl" \
  || fail "a passing shard hid a killed shard in the graph package evidence"

# The worker limit bounds how many shards run at once: two workers run the two
# shards together, one worker never overlaps them.
promoted_peak() {
  local jobs="$1" await="$2" dir="$TMP/race-active-$1"
  mkdir -p "$dir"
  : >"$RACE_TEST_LOG"
  ( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
      GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
      RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_JOBS="$jobs" \
      RACE_TEST_ACTIVE_DIR="$dir" RACE_TEST_AWAIT_ACTIVE="$await" \
      script/race-test.sh short ) >"$TMP/race-graph-jobs-$jobs.out" 2>&1 \
    || fail "race-short graph fixture failed with $jobs promoted workers"
  sort -n "$dir/seen" | tail -1
}
[ "$(promoted_peak 2 2)" = 2 ] \
  || fail "race-short did not run two promoted shards together with two workers"
[ "$(promoted_peak 1 1)" = 1 ] \
  || fail "race-short ran promoted shards together past a one-worker limit"

# A listed test that no shard reports fails the phase by name, even though
# every go test process exits zero.
: >"$RACE_TEST_LOG"
if ( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
    RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_JOBS=2 \
    RACE_TEST_PHANTOM=TestGraphFixtureNeverRuns script/race-test.sh short ) \
    >"$TMP/race-graph-missing.out" 2>&1; then
  fail "race-short passed although a listed promoted test reported no result"
fi
grep -Eq 'reported no result for: .*TestGraphFixtureNeverRuns' "$TMP/race-graph-missing.out" \
  || fail "race-short did not name the promoted test that reported no result"
grep -Fq '"package": "github.com/beamfall/core/internal/graph", "status": "fail"' \
  "$RACE_EVIDENCE/race-short-packages.jsonl" \
  || fail "race-short recorded a package with an unreported test as passed"

# One shard keeps the single unsharded command.
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_GRAPH_BASE" GATE_DIFF_HEAD=HEAD RACE_TEST_EXECUTE=1 \
    RACE_SHORT_PROMOTED_SHARDS=1 script/race-test.sh short ) \
  >"$TMP/race-graph-one.out" 2>&1 || fail "race-short unsharded graph fixture failed"
if [ "$(wc -l <"$RACE_TEST_LOG" | tr -d ' ')" -ne 1 ] \
  || ! grep -Fqx "$PROMOTED_GRAPH_ARGS" "$RACE_TEST_LOG"; then
  fail "race-short did not execute graph with the exact unsharded promoted arguments"
fi

: >"$TMP/promoted.ok"
}

remaining_cases() {
set +m
trap 'exit 143' TERM
# A changed non-Go file consumed through go:embed also invalidates diff scope.
printf 'changed\n' >"$RACE_REPO/internal/embedder/asset.txt"
git -C "$RACE_REPO" add internal/embedder/asset.txt
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm change-embed
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD script/race-test.sh short ) \
  >"$TMP/race-embed-full.out" 2>&1 || fail "race-short embed fallback failed"
python3 - "$RACE_EVIDENCE/race-short-discovery.json" <<'PY'
import json
import sys

evidence = json.load(open(sys.argv[1], encoding="utf-8"))
if evidence.get("scope") != "full":
    raise SystemExit(f"gate_scope_test: embedded input did not select full scope: {evidence!r}")
PY

# A module-graph input invalidates package-scoped discovery and must run the
# full race-short tree, including the otherwise unrelated package.
printf '\n' >>"$RACE_REPO/go.mod"
git -C "$RACE_REPO" add go.mod
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm change-module

# Merge and merge-train provide their sealed, post-rebase base/head pair via
# GATE_BASE_SHA/GATE_HEAD_SHA. That pair must win even when main has advanced.
RACE_HEAD="$(git -C "$RACE_REPO" rev-parse HEAD)"
( cd "$RACE_REPO" && . "$FUNCS" && GATE_BASE_SHA="$RACE_BASE" && \
    GATE_HEAD_SHA="$RACE_HEAD" && configure_race_short_scope && \
    printf '%s\n%s\n' "$GATE_DIFF_BASE" "$GATE_DIFF_HEAD" ) \
  >"$TMP/race-gate-scope"
[ "$(sed -n '1p' "$TMP/race-gate-scope")" = "$RACE_BASE" ] \
  || fail "race-short gate scope did not preserve the sealed rebase base"
[ "$(sed -n '2p' "$TMP/race-gate-scope")" = "$RACE_HEAD" ] \
  || fail "race-short gate scope did not preserve the sealed gate head"

: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD script/race-test.sh short ) \
  >"$TMP/race-full.out" 2>&1 || {
    cat "$TMP/race-full.out" >&2
    fail "race-short full fallback failed"
  }
python3 - "$RACE_EVIDENCE/race-short-discovery.json" <<'PY'
import json
import sys

evidence = json.load(open(sys.argv[1], encoding="utf-8"))
if evidence.get("scope") != "full":
    raise SystemExit(f"gate_scope_test: go.mod did not select full scope: {evidence!r}")
PY
grep -Fq 'github.com/beamfall/core/internal/unrelated' "$RACE_TEST_LOG" \
  || fail "race-short go.mod fallback omitted an unrelated full-tree package"
grep -Fq -- 'resolved ordinary: go test -race -short -count=1 -p 4 -parallel 2 -test.timeout=1800s ' "$TMP/race-full.out" \
  || fail "race-short default ordinary flags drifted from -p 4 -test.timeout=1800s"
grep -Fq -- 'test -race -short -count=1 -p 4 -parallel 2 -test.timeout=1800s -json ' "$RACE_TEST_LOG" \
  || fail "race-short default go test ordinary flags drifted from -p 4 -test.timeout=1800s"

# Hosted CI overrides (RACE_SHORT_ORDINARY_TIMEOUT / RACE_SHORT_ORDINARY_P)
# adjust the ordinary phase in both sequential and overlap modes without
# altering the promoted or focused phases.
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    RACE_SHORT_ORDINARY_TIMEOUT=1800s RACE_SHORT_ORDINARY_P=2 \
    GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD script/race-test.sh short ) \
  >"$TMP/race-full-override.out" 2>&1 || {
    cat "$TMP/race-full-override.out" >&2
    fail "race-short ordinary override full fallback failed"
  }
grep -Fq -- 'resolved ordinary: go test -race -short -count=1 -p 2 -parallel 2 -test.timeout=1800s ' "$TMP/race-full-override.out" \
  || fail "race-short did not honor RACE_SHORT_ORDINARY_TIMEOUT/P in explain output"
grep -Fq -- 'test -race -short -count=1 -p 2 -parallel 2 -test.timeout=1800s -json ' "$RACE_TEST_LOG" \
  || fail "race-short did not pass overridden ordinary flags to go test"
grep -Fq -- 'test -race -short -count=1 -p 4 -parallel 2 -test.timeout=600s -run ' "$RACE_TEST_LOG" \
  || fail "race-short ordinary override mutated focused hot-package flags"

# Verify overlap mode (ordinary + promoted running concurrently) honors the
# ordinary overrides too.
git -C "$RACE_REPO" checkout -qb overlap-override "$RACE_BASE"
printf '\n// overlap ordinary change\n' >>"$RACE_REPO/internal/foo/foo.go"
printf '\n// overlap promoted change\n' >>"$RACE_REPO/internal/graph/graph.go"
git -C "$RACE_REPO" add internal/foo/foo.go internal/graph/graph.go
git -C "$RACE_REPO" -c user.name=t -c user.email=t@e.com commit -qm overlap-change
: >"$RACE_TEST_LOG"
( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    RACE_SHORT_ORDINARY_TIMEOUT=1500s RACE_SHORT_ORDINARY_P=2 \
    RACE_SHORT_OVERLAP=1 RACE_SHORT_PROMOTED_SHARDS=1 \
    GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD script/race-test.sh short ) \
  >"$TMP/race-overlap-override.out" 2>&1 || {
    cat "$TMP/race-overlap-override.out" >&2
    fail "race-short overlap override failed"
  }
grep -Fq -- 'test -race -short -count=1 -p 2 -parallel 2 -test.timeout=1500s -json github.com/beamfall/core/internal/consumer github.com/beamfall/core/internal/foo' "$RACE_TEST_LOG" \
  || fail "race-short overlap mode did not pass overridden ordinary flags"
grep -Fq -- 'test -race -short -count=1 -p 1 -parallel 2 -test.timeout=3600s -json github.com/beamfall/core/internal/graph' "$RACE_TEST_LOG" \
  || fail "race-short overlap mode mutated promoted flags"
grep -Fq -- 'test -race -short -count=1 -p 4 -parallel 2 -test.timeout=600s -run ' "$RACE_TEST_LOG" \
  || fail "race-short overlap mode mutated focused flags"

# Invalid ordinary overrides must fail closed before running go test.
for bad_env in \
  "RACE_SHORT_ORDINARY_TIMEOUT=0s" \
  "RACE_SHORT_ORDINARY_TIMEOUT=600" \
  "RACE_SHORT_ORDINARY_TIMEOUT=-10s" \
  "RACE_SHORT_ORDINARY_TIMEOUT=600s -v" \
  "RACE_SHORT_ORDINARY_P=0" \
  "RACE_SHORT_ORDINARY_P=abc"; do
  : >"$RACE_TEST_LOG"
  key="${bad_env%%=*}"
  val="${bad_env#*=}"
  if ( cd "$RACE_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
      env "$key=$val" GATE_DIFF_BASE="$RACE_BASE" GATE_DIFF_HEAD=HEAD \
      script/race-test.sh short ) >"$TMP/race-bad-override.out" 2>&1; then
    fail "race-short accepted invalid override $bad_env"
  fi
  [ ! -s "$RACE_TEST_LOG" ] || fail "race-short invoked go test after invalid override $bad_env"
done

# Hosted GitHub Actions gate/race workflow invariants: full history checkout,
# diff-scope resolution (including pull_request merge commits and all-zero
# push before SHA guard), and hosted CI ordinary timeout/parallelism overrides.
GATE_WORKFLOW_RESOLVER="$TMP/resolve-race-diff-scope.sh"
python3 - "$ROOT/.github/workflows/gate.yml" "$GATE_WORKFLOW_RESOLVER" <<'PY'
from pathlib import Path
import re
import sys
import textwrap

workflow = Path(sys.argv[1]).read_text(encoding="utf-8")
resolver_out = Path(sys.argv[2])

match = re.search(r"^  race:\n(?P<body>.*?)(?:^  [A-Za-z0-9_-]+:\n|\Z)", workflow, re.MULTILINE | re.DOTALL)
if not match:
    raise SystemExit("gate_scope_test: missing race job in .github/workflows/gate.yml")
race_job = match.group("body")

if "fetch-depth: 0" not in race_job:
    raise SystemExit("gate_scope_test: gate.yml race job must use fetch-depth: 0 on actions/checkout")
if 'RACE_SHORT_ORDINARY_TIMEOUT: "1800s"' not in race_job and "RACE_SHORT_ORDINARY_TIMEOUT: '1800s'" not in race_job and "RACE_SHORT_ORDINARY_TIMEOUT: 1800s" not in race_job:
    raise SystemExit("gate_scope_test: gate.yml race job must override RACE_SHORT_ORDINARY_TIMEOUT to 1800s")
if 'RACE_SHORT_ORDINARY_P: "2"' not in race_job and "RACE_SHORT_ORDINARY_P: '2'" not in race_job and "RACE_SHORT_ORDINARY_P: 2" not in race_job:
    raise SystemExit("gate_scope_test: gate.yml race job must cap RACE_SHORT_ORDINARY_P to 2")

step_match = re.search(
    r"- name:\s*resolve race diff scope\b(?P<step>.*?)(?=\n[ \t]*- name:|\Z)",
    race_job,
    re.DOTALL,
)
if not step_match:
    raise SystemExit("gate_scope_test: gate.yml race job missing 'resolve race diff scope' step")
run_match = re.search(
    r"\n\s+run:\s*\|\n(?P<script>(?:[ \t]{10,}[^\n]*(?:\n|\Z)|[ \t]*\n)+)",
    step_match.group("step"),
)
if not run_match:
    raise SystemExit("gate_scope_test: 'resolve race diff scope' step missing multiline run block")
script = textwrap.dedent(run_match.group("script")) + "\n"
resolver_out.write_text("#!/usr/bin/env bash\nset -euo pipefail\n" + script, encoding="utf-8")
PY
chmod +x "$GATE_WORKFLOW_RESOLVER"

CI_REPO="$TMP/ci-scope-repo"
mkdir -p "$CI_REPO/script" "$CI_REPO/internal/foo" "$CI_REPO/internal/unrelated"
cp "$ROOT/script/race-test.sh" "$CI_REPO/script/race-test.sh"
chmod +x "$CI_REPO/script/race-test.sh"
cat >"$CI_REPO/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
printf 'package foo\nfunc Value() int { return 1 }\n' >"$CI_REPO/internal/foo/foo.go"
printf 'package unrelated\nfunc Value() int { return 2 }\n' >"$CI_REPO/internal/unrelated/unrelated.go"
git -C "$CI_REPO" init -qb main
git -C "$CI_REPO" add .
git -C "$CI_REPO" -c user.name=t -c user.email=t@e.com commit -qm main1
CI_MAIN1="$(git -C "$CI_REPO" rev-parse HEAD)"

# PR branched from main1 while main later advances to main2.
git -C "$CI_REPO" checkout -qb pr-branch "$CI_MAIN1"
printf '\n// pr change\n' >>"$CI_REPO/internal/foo/foo.go"
git -C "$CI_REPO" add internal/foo/foo.go
git -C "$CI_REPO" -c user.name=t -c user.email=t@e.com commit -qm pr-tip
CI_PR_HEAD="$(git -C "$CI_REPO" rev-parse HEAD)"

git -C "$CI_REPO" checkout -q main
printf '\n// main2 change\n' >>"$CI_REPO/internal/unrelated/unrelated.go"
git -C "$CI_REPO" add internal/unrelated/unrelated.go
git -C "$CI_REPO" -c user.name=t -c user.email=t@e.com commit -qm main2
CI_MAIN2="$(git -C "$CI_REPO" rev-parse HEAD)"

# GitHub pull_request checkout checks out the merge commit Merge(main2, pr-tip).
git -C "$CI_REPO" checkout -qb pr-merge "$CI_MAIN2"
git -C "$CI_REPO" merge --no-ff -q -m "merge pr" "$CI_PR_HEAD"
CI_PR_MERGE="$(git -C "$CI_REPO" rev-parse HEAD)"

run_ci_resolver() {
  local env_file="$1"
  : >"$env_file"
  ( cd "$CI_REPO" && GITHUB_ENV="$env_file" bash "$GATE_WORKFLOW_RESOLVER" )
}

CI_ENV="$TMP/ci-github.env"
EVENT_NAME=pull_request PR_BASE="$CI_MAIN2" PUSH_BEFORE="" HEAD_SHA="$CI_PR_MERGE" \
  run_ci_resolver "$CI_ENV"
grep -Fxq "GATE_DIFF_BASE=$CI_MAIN2" "$CI_ENV" \
  || fail "gate.yml resolver did not use PR base for merge commit"
grep -Fxq "GATE_DIFF_HEAD=$CI_PR_MERGE" "$CI_ENV" \
  || fail "gate.yml resolver did not use checked-out merge HEAD"

: >"$RACE_TEST_LOG"
(
  set -a; . "$CI_ENV"; set +a
  cd "$CI_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    RACE_SHORT_ORDINARY_TIMEOUT=1800s RACE_SHORT_ORDINARY_P=2 \
    script/race-test.sh short
) >"$TMP/ci-pr-race.out" 2>&1 || {
  cat "$TMP/ci-pr-race.out" >&2
  fail "resolved PR diff scope failed in race-test.sh"
}
python3 - "$RACE_EVIDENCE/race-short-discovery.json" <<'PY'
import json
import sys

evidence = json.load(open(sys.argv[1], encoding="utf-8"))
if evidence.get("scope") != "diff" or evidence.get("changed_packages") != ["github.com/beamfall/core/internal/foo"]:
    raise SystemExit(f"gate_scope_test: CI PR merge commit did not stay diff-scoped: {evidence!r}")
PY
grep -Fq 'github.com/beamfall/core/internal/foo' "$RACE_TEST_LOG" \
  || fail "CI PR diff scope omitted changed package"
if grep -Fq 'github.com/beamfall/core/internal/unrelated' "$RACE_TEST_LOG"; then
  fail "CI PR diff scope ran unrelated package"
fi

# Checkout directly on PR_HEAD behind main2 falls back cleanly via merge-base.
git -C "$CI_REPO" checkout -q "$CI_PR_HEAD"
EVENT_NAME=pull_request PR_BASE="$CI_MAIN2" PUSH_BEFORE="" HEAD_SHA="$CI_PR_HEAD" \
  run_ci_resolver "$CI_ENV"
grep -Fxq "GATE_DIFF_BASE=$CI_MAIN1" "$CI_ENV" \
  || fail "gate.yml resolver did not fall back to merge-base when HEAD is behind PR base"
grep -Fxq "GATE_DIFF_HEAD=$CI_PR_HEAD" "$CI_ENV" \
  || fail "gate.yml resolver did not preserve HEAD on merge-base fallback"

# Normal push sets before/sha.
git -C "$CI_REPO" checkout -q "$CI_MAIN2"
EVENT_NAME=push PR_BASE="" PUSH_BEFORE="$CI_MAIN1" HEAD_SHA="$CI_MAIN2" \
  run_ci_resolver "$CI_ENV"
grep -Fxq "GATE_DIFF_BASE=$CI_MAIN1" "$CI_ENV" \
  || fail "gate.yml resolver did not pass push before SHA"
grep -Fxq "GATE_DIFF_HEAD=$CI_MAIN2" "$CI_ENV" \
  || fail "gate.yml resolver did not pass push head SHA"

# First push with all-zero before SHA leaves GATE_DIFF_BASE empty cleanly.
EVENT_NAME=push PR_BASE="" PUSH_BEFORE="0000000000000000000000000000000000000000" HEAD_SHA="$CI_MAIN2" \
  run_ci_resolver "$CI_ENV"
grep -Fxq "GATE_DIFF_BASE=" "$CI_ENV" \
  || fail "gate.yml resolver did not clear all-zero push before SHA"
grep -Fxq "GATE_DIFF_HEAD=$CI_MAIN2" "$CI_ENV" \
  || fail "gate.yml resolver did not preserve push head SHA on initial branch push"
: >"$RACE_TEST_LOG"
(
  set -a; . "$CI_ENV"; set +a
  cd "$CI_REPO" && PATH="$RACE_SHIM:$PATH" AGENT_EVIDENCE_DIR="$RACE_EVIDENCE" \
    RACE_SHORT_ORDINARY_TIMEOUT=1800s RACE_SHORT_ORDINARY_P=2 \
    script/race-test.sh short
) >"$TMP/ci-push-zero.out" 2>&1 || {
  cat "$TMP/ci-push-zero.out" >&2
  fail "all-zero push before SHA fallback failed in race-test.sh"
}
grep -Fq 'full scope (GATE_DIFF_BASE unset)' "$TMP/ci-push-zero.out" \
  || fail "all-zero push before SHA did not fall back cleanly as GATE_DIFF_BASE unset"
grep -Fq -- 'test -race -short -count=1 -p 2 -parallel 2 -test.timeout=1800s -json ' "$RACE_TEST_LOG" \
  || fail "all-zero push full scope did not receive hosted CI ordinary flags"
unset RACE_TEST_LOG

# 4. Dispatch proof. `GATE_PREFLIGHT=1` must reach the lane and stop there, and
# leaving it unset must still reach the whole gate — the preflight lane is only
# safe to add because it cannot alter what `make gate` runs. Executed, not
# asserted structurally: the real gate.sh drives its real control flow with its
# step runners swapped for recorders, so the capacity flock, the process
# supervisor and every actual step stay untouched.
DISPATCH_ROOT="$TMP/dispatch"
mkdir -p "$DISPATCH_ROOT/tools/gate"
DISPATCH_GATE="$DISPATCH_ROOT/tools/gate/gate.sh"
sed -E 's/^(run_step|run_scoped_step|start_parallel_step|wait_parallel|gate_full_rss_start|gate_full_rss_stop|run_cert_demo_tests)\(\) \{/recorded_\1_original() {/' \
  "$ROOT/tools/gate/gate.sh" >"$DISPATCH_GATE"
python3 - "$DISPATCH_GATE" <<'PY'
from pathlib import Path
import sys

path = Path(sys.argv[1])
text = path.read_text()
anchor = "\nvalidate_gate_mode\n"
if anchor not in text:
    raise SystemExit("gate_scope_test: gate.sh lost its validate_gate_mode call site")
recorders = """
run_step() { printf '%s\\n' "$1" >>"$GATE_DISPATCH_LOG"; }
run_scoped_step() { printf '%s\\n' "$1" >>"$GATE_DISPATCH_LOG"; }
start_parallel_step() { local slot="$1"; shift; printf '%s\\n' "$1" >>"$GATE_DISPATCH_LOG"; printf -v "$slot" '%s' 0; }
wait_parallel() { :; }
gate_full_rss_start() { :; }
gate_full_rss_stop() { :; }
run_cert_demo_tests() { printf 'certification demo server test\\n' >>"$GATE_DISPATCH_LOG"; }
"""
path.write_text(text.replace(anchor, recorders + anchor, 1))
PY
chmod +x "$DISPATCH_GATE"

run_dispatch() {  # run_dispatch <logfile> <outfile> [env assignments...]
  local log="$1" out="$2"
  shift 2
  : >"$log"
  # GATE_LINUX comes from `make gate-linux`; it would turn the compose step into a SKIP
  # on a host without Compose, so the stubbed full gate would never record it.
  env -u GATE_PREFLIGHT -u GATE_LINUX BEAMFALL_GATE_CAPACITY_HELD=1 GATE_PROCESS_SUPERVISED=1 \
    BEAMFALL_GATE_FIXTURE_GUARDED=1 \
    AGENT_EVIDENCE_DIR="$TMP/dispatch-evidence" GATE_DISPATCH_LOG="$log" \
    "$@" "$DISPATCH_GATE" >"$out" 2>&1
}

run_dispatch "$TMP/dispatch-preflight.log" "$TMP/dispatch-preflight.out" GATE_PREFLIGHT=1 \
  || fail "GATE_PREFLIGHT=1 did not complete the preflight lane"
grep -Fqx "gate-preflight: green" "$TMP/dispatch-preflight.out" \
  || fail "preflight mode did not report its own verdict"
if grep -Fqx "gate: green" "$TMP/dispatch-preflight.out"; then
  fail "preflight mode fell through into the full gate"
fi
cmp -s "$PREFLIGHT_MANIFEST" "$TMP/dispatch-preflight.log" \
  || fail "preflight mode ran a step set other than the declared lane"

run_dispatch "$TMP/dispatch-full.log" "$TMP/dispatch-full.out" GATE_PREFLIGHT=0 \
  || fail "the full gate no longer completes with the preflight branch present"
grep -Fqx "gate: green" "$TMP/dispatch-full.out" \
  || fail "the full gate lost its green verdict"
for expensive in "go build" "race-short" "go test + line-coverage ratchet"; do
  grep -Fqx "$expensive" "$TMP/dispatch-full.log" \
    || fail "the full gate stopped running an expensive lane: $expensive"
  if grep -Fqx "$expensive" "$TMP/dispatch-preflight.log"; then
    fail "the preflight lane pulled in an expensive gate lane: $expensive"
  fi
done
while IFS= read -r member; do
  grep -Fqx "$member" "$TMP/dispatch-full.log" \
    || fail "preflight member is not executed by the full gate: $member"
done <"$PREFLIGHT_MANIFEST"

REPO="$TMP/repo"
mkdir -p "$REPO/script" "$REPO/docs" "$REPO/contracts"
git -C "$REPO" init -qb main
echo base > "$REPO/docs/note.md"
echo base > "$REPO/contracts/registry.json"
git -C "$REPO" add docs/note.md contracts/registry.json
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm base

# Each probe runs in a subshell inside the fixture repo with the extracted funcs.
probe() {  # probe <scope> -> exit status of scope_matches
  ( cd "$REPO" && unset GATE_BASE_SHA GATE_HEAD_SHA && . "$FUNCS" && scope_matches "$1" )
}

assert_script_path_matches() {
  local candidate="$1"
  (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$candidate"; }
    scope_matches script
  ) || fail "orchestration input did not match script scope: $candidate"
}

assert_script_path_skips() {
  local candidate="$1"
  if (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$candidate"; }
    scope_matches script
  ); then
    fail "proven-unrelated path matched script scope: $candidate"
  fi
}

smoke_dispatch_for_path() {
  local candidate="$1"
  (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$candidate"; }
    run_step() { printf 'RUN\t%s\n' "$1"; }
    gate_metric() { printf 'METRIC\t%s\t%s\t%s\n' "$1" "$2" "$5"; }
    run_scoped_step "web UI E2E smoke (pre-gate)" webe2e make web-ui-e2e-smoke
  )
}

assert_smoke_path_runs() {
  local candidate="$1" output step
  output="$(smoke_dispatch_for_path "$candidate")" \
    || fail "web UI E2E smoke dispatch failed for covered input: $candidate"
  for step in "web UI E2E smoke (pre-gate)"; do
    grep -Fqx $'RUN\t'"$step" <<<"$output" \
      || fail "covered input did not RUN $step: $candidate"
  done
  [[ "$(grep -c $'^RUN\t' <<<"$output")" == "1" ]] \
    || fail "covered input must RUN exactly one web UI E2E smoke step: $candidate"
  if grep -Eq '^(SKIP|METRIC)' <<<"$output"; then
    fail "covered input recorded a smoke skip: $candidate"
  fi
}

assert_smoke_path_skips() {
  local candidate="$1" output step
  output="$(smoke_dispatch_for_path "$candidate")" \
    || fail "web UI E2E smoke dispatch failed for unrelated input: $candidate"
  for step in "web UI E2E smoke (pre-gate)"; do
    grep -Fqx $'METRIC\t'"$step"$'\tskip\tscope:webe2e' <<<"$output" \
      || fail "unrelated input did not record SKIP evidence for $step: $candidate"
    grep -Fqx "SKIP $step elapsed_s=0 (no webe2e changes)" <<<"$output" \
      || fail "unrelated input did not log scoped SKIP for $step: $candidate"
  done
  if grep -Eq '(^|[[:space:]])PASS([[:space:]]|$)|^RUN' <<<"$output"; then
    fail "unrelated input recorded smoke PASS/RUN instead of SKIP: $candidate"
  fi
}

# Every repository input class consumed by the orchestration support suite
# selects its script-scoped step.
for covered in \
  script/check-contract-registry.py \
  tools/gate/gate.sh \
  tools/orient/orient.sh \
  AGENTS.md \
  Makefile \
  go.mod \
  .github/workflows/release.yml \
  contracts/registry.json \
  internal/conformance/wire-contract-v1.json \
  cmd/ioe2e/main.go \
  internal/racefixture/race_fixture_test.go \
  internal/server/server.go \
  internal/web/app/package.json; do
  assert_script_path_matches "$covered"
done

# `cmd/ioe2e release-packages` walks internal/ and cmd/ for *_test.go, so every Go test file
# under them is a consumed suite input even though their non-test sources are skipped below.
# Without these cases the broad internal/cmd skip silently blinds the suites to their own inputs.
for consumed_test in \
  internal/backup/s3bucket_test.go \
  internal/ioe2e/lifecycle_test.go \
  cmd/beamfalld/main_test.go; do
  assert_script_path_matches "$consumed_test"
done

# Narrow docs and store changes cannot reach the orchestration support suite.
assert_script_path_skips docs/note.md
assert_script_path_skips internal/store/embeddings.go
# ...but only their non-test sources: the sibling _test.go above must still run.
assert_script_path_skips internal/store/embeddings_helper.go
assert_script_path_skips cmd/beamfalld/flags.go

# Unknown path classes fail broad until they are explicitly proven unrelated.
assert_script_path_matches new-area/input.txt

# The Playwright smoke drives the embedded app through the real Go server. Its
# scheduling scope therefore covers both sides plus the direct runner/config
# inputs, while a store-only change skips the smoke step with SKIP evidence.
for webe2e_input in \
  internal/web/app/src/App.tsx \
  internal/web/app/playwright.config.ts \
  internal/web/app/package-lock.json \
  internal/server/server.go \
  cmd/beamfall/main.go \
  Makefile \
  go.mod \
  script/web-ui-e2e-smoke.sh \
  script/test-process-supervisor.py \
  tools/gate/web_runner_test.sh; do
  assert_smoke_path_runs "$webe2e_input"
done
assert_smoke_path_skips internal/store/embeddings.go

# Certification keeps the old broad source coverage while orchestration narrows.
for covered in docs/note.md internal/store/embeddings.go new-area/input.txt; do
  (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$covered"; }
    scope_matches cert
  ) || fail "cert scope stopped matching its prior broad input: $covered"
done

# The image build is deliberately narrower than the broad script suite. Prove
# every production input selects it and a nearby non-input does not.
for covered in Dockerfile go.mod internal/ffmpeg/ffmpeg.pin internal/ffmpeg/ffmpeg.lock tools/ffmpeg/build.sh; do
  (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$covered"; }
    scope_matches image
  ) || fail "covered image input did not match image scope: $covered"
done
if (
  cd "$REPO"
  . "$FUNCS"
  changed_paths() { printf '%s\n' go.sum; }
  scope_matches image
); then
  fail "uncovered input matched image scope"
fi

# CORE-0947: the tone-map step needs a Docker daemon. With one it always runs;
# without one it skips only when the diff provably cannot reach it, and the skip
# is recorded as a scope skip (refused in release mode by gate_metric).
tonemap_dispatch() {  # tonemap_dispatch <docker:yes|no> <changed path|""> [GATE_MODE]
  local docker="$1" candidate="$2" mode="${3:-normal}"
  (
    cd "$REPO"
    . "$FUNCS"
    export GATE_MODE="$mode"
    changed_paths() { [ -z "$candidate" ] || printf '%s\n' "$candidate"; }
    docker_daemon_available() { [ "$docker" = yes ]; }
    run_step() { printf 'RUN\t%s\n' "$1"; }
    gate_metric() { printf 'METRIC\t%s\t%s\t%s\n' "$1" "$2" "$5"; }
    run_docker_step "pinned FFmpeg tone-map conformance" tonemap make ffmpeg-tonemap-conforming
  )
}
tonemap_step="pinned FFmpeg tone-map conformance"
for candidate in "" docs/note.md internal/store/embeddings.go internal/ffmpeg/tonemap.go; do
  [ "$(tonemap_dispatch yes "$candidate")" = $'RUN\t'"$tonemap_step" ] \
    || fail "tone-map step must always run with a Docker daemon: ${candidate:-<no diff>}"
done
for candidate in internal/ffmpeg/tonemap.go internal/ffmpeg/ffmpeg.lock internal/ffmpeg/testdata/x.json \
  go.mod go.sum tools/gate/ffmpeg-tonemap-conforming.sh Dockerfile tools/ffmpeg/build.sh; do
  [ "$(tonemap_dispatch no "$candidate")" = $'RUN\t'"$tonemap_step" ] \
    || fail "tone-map input must still run (and fail closed) without Docker: $candidate"
done
for candidate in "" docs/note.md internal/store/embeddings.go internal/playback/x.go \
  tools/gate/gate.sh Makefile; do
  output="$(tonemap_dispatch no "$candidate")"
  grep -Fqx $'METRIC\t'"$tonemap_step"$'\tskip\tscope:tonemap:no-docker-daemon' <<<"$output" \
    || fail "unrelated change without Docker did not record scope SKIP evidence: ${candidate:-<no diff>}"
  grep -q "^SKIP $tonemap_step elapsed_s=0 (no Docker daemon" <<<"$output" \
    || fail "unrelated change without Docker did not log the Docker SKIP: ${candidate:-<no diff>}"
  if grep -q '^RUN' <<<"$output"; then fail "unrelated change without Docker ran the tone-map step"; fi
done
[ "$(tonemap_dispatch no "" release)" = $'RUN\t'"$tonemap_step" ] \
  || fail "release mode must run the tone-map step even without Docker"
# CORE-1039: the web UI E2E smoke can only pass on macOS (CORE-1112 goldens).
# On macOS it follows its webe2e scope; elsewhere it SKIPs with that reason as a
# scope skip, except in release mode, where it runs and fails closed.
smoke_dispatch() {  # smoke_dispatch <macos:yes|no> <changed path|""> [GATE_MODE]
  local macos="$1" candidate="$2" mode="${3:-normal}"
  (
    cd "$REPO"
    . "$FUNCS"
    export GATE_MODE="$mode"
    changed_paths() { [ -z "$candidate" ] || printf '%s\n' "$candidate"; }
    macos_host() { [ "$macos" = yes ]; }
    run_step() { printf 'RUN\t%s\n' "$1"; }
    gate_metric() { printf 'METRIC\t%s\t%s\t%s\n' "$1" "$2" "$5"; }
    run_macos_step "web UI E2E smoke (pre-gate)" webe2e make web-ui-e2e-smoke
  )
}
smoke_step="web UI E2E smoke (pre-gate)"
[ "$(smoke_dispatch yes internal/web/app/src/main.tsx)" = $'RUN\t'"$smoke_step" ] \
  || fail "web smoke must run on macOS for a web change"
grep -Fqx $'METRIC\t'"$smoke_step"$'\tskip\tscope:webe2e' <<<"$(smoke_dispatch yes docs/note.md)" \
  || fail "web smoke on macOS must keep its webe2e scope skip for an unrelated change"
# Off macOS a change the smoke cannot reach keeps the ordinary scope skip (CORE-4852: a routed
# gate then runs no smoke on the Mac); the rest skip as macOS-only.
for candidate in "" docs/note.md; do
  output="$(smoke_dispatch no "$candidate")"
  grep -Fqx $'METRIC\t'"$smoke_step"$'\tskip\tscope:webe2e' <<<"$output" \
    || fail "web smoke off macOS must keep its webe2e scope skip: ${candidate:-<no diff>}"
  grep -Fqx "SKIP $smoke_step elapsed_s=0 (no webe2e changes)" <<<"$output" \
    || fail "web smoke off macOS out of scope did not print the scope SKIP: ${candidate:-<no diff>}"
  if grep -q '^RUN' <<<"$output"; then fail "web smoke ran off macOS: ${candidate:-<no diff>}"; fi
done
for candidate in internal/web/app/src/main.tsx Makefile; do
  output="$(smoke_dispatch no "$candidate")"
  grep -Fqx $'METRIC\t'"$smoke_step"$'\tskip\tscope:webe2e:not-macos' <<<"$output" \
    || fail "web smoke off macOS did not record scope SKIP evidence: ${candidate:-<no diff>}"
  grep -q "^SKIP $smoke_step elapsed_s=0 (needs a macOS host: .*CORE-1112" <<<"$output" \
    || fail "web smoke off macOS did not state why it skipped: ${candidate:-<no diff>}"
  if grep -q '^RUN' <<<"$output"; then fail "web smoke ran off macOS: ${candidate:-<no diff>}"; fi
done
[ "$(smoke_dispatch no "" release)" = $'RUN\t'"$smoke_step" ] \
  || fail "release mode must run the web smoke off macOS"

# Exercise the real daemon and Buildx probes with a stub Docker CLI.
mkdir -p "$TMP/docker-bin"
cat >"$TMP/docker-bin/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >>"$MOCK_DOCKER_LOG"
case "$*" in
  info) [ "$MOCK_DOCKER" != no-daemon ] ;;
  "buildx version") [ "$MOCK_DOCKER" != no-buildx ] ;;
  "version --format {{.Server.Arch}}") printf 'arm64\n' ;;
  "buildx build --load "* | "create --name "* | "rm -f "* | "image rm -f "*) ;;
  "cp "*)
    [ "$#" -eq 3 ] && [[ "$2" == */. ]] && [ -f "${2%/.}/ffmpeg.test" ] && [[ "$3" == *:/work ]]
    ;;
  "start --attach "*)
    exit "${MOCK_DOCKER_START_RC:-0}"
    ;;
  *) exit 97 ;;
esac
EOF
chmod +x "$TMP/docker-bin/docker"

tonemap_precondition() {  # tonemap_precondition <yes|no-daemon|no-buildx> <changed path|""> [GATE_MODE]
  local docker="$1" candidate="$2" mode="${3:-normal}"
  : >"$TMP/tonemap-docker.log"
  (
    cd "$REPO"
    . "$FUNCS"
    export GATE_MODE="$mode"
    changed_paths() { [ -z "$candidate" ] || printf '%s\n' "$candidate"; }
    PATH="$TMP/docker-bin:$PATH" MOCK_DOCKER="$docker" MOCK_DOCKER_LOG="$TMP/tonemap-docker.log" \
      tonemap_docker_precondition
  ) >"$TMP/tonemap-precondition.log" 2>&1
}
if tonemap_precondition no-buildx docs/note.md; then
  fail "precondition passed with reachable Docker but no Buildx"
fi
if ! grep -Fq 'brew install docker-buildx' "$TMP/tonemap-precondition.log" \
  || ! grep -Fq 'into ~/.docker/cli-plugins' "$TMP/tonemap-precondition.log"; then
  fail "missing Buildx diagnostic does not explain how to install the plugin"
fi
tonemap_precondition yes internal/ffmpeg/tonemap.go || fail "precondition failed with Docker and Buildx"
grep -Fxq 'buildx version' "$TMP/tonemap-docker.log" || fail "precondition did not probe the Buildx plugin"
tonemap_precondition no-daemon docs/note.md || fail "precondition failed for a change the tone-map step skips"
grep -Fxq 'info' "$TMP/tonemap-docker.log" || fail "precondition did not probe the Docker daemon"
if grep -Fxq 'buildx version' "$TMP/tonemap-docker.log"; then
  fail "precondition checked Buildx for a Docker skip"
fi
tonemap_precondition no-daemon "" || fail "precondition failed on a clean tree without Docker"
if tonemap_precondition no-daemon internal/ffmpeg/tonemap.go; then
  fail "precondition passed for a tone-map input without Docker"
fi
grep -q 'Fix: start a Docker daemon' "$TMP/tonemap-precondition.log" \
  || fail "precondition failure does not name the fix"
if tonemap_precondition no-daemon "" release; then
  fail "precondition passed a release gate without Docker"
fi

: >"$TMP/tonemap-docker.log"
if PATH="$TMP/docker-bin:$PATH" MOCK_DOCKER=no-buildx MOCK_DOCKER_LOG="$TMP/tonemap-docker.log" \
  "$ROOT/tools/gate/ffmpeg-tonemap-conforming.sh" >"$TMP/tonemap-standalone.log" 2>&1; then
  fail "standalone tone-map script passed without Buildx"
fi
if ! grep -Fq 'brew install docker-buildx' "$TMP/tonemap-standalone.log" \
  || ! grep -Fq 'into ~/.docker/cli-plugins' "$TMP/tonemap-standalone.log"; then
  fail "standalone script did not explain how to install Buildx"
fi
if grep -Eq '^build(x build)? ' "$TMP/tonemap-docker.log"; then
  fail "standalone script attempted a Docker build without Buildx"
fi

cat >"$TMP/docker-bin/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$#" == 7 && "$1 $2 $3 $4 $5 $6" == 'test -c -tags tonemap_conformance ./internal/ffmpeg -o' ]]
: >"$7"
EOF
chmod +x "$TMP/docker-bin/go"
: >"$TMP/tonemap-docker.log"
PATH="$TMP/docker-bin:$PATH" MOCK_DOCKER=yes MOCK_DOCKER_LOG="$TMP/tonemap-docker.log" DOCKER_BUILDKIT=0 \
  "$ROOT/tools/gate/ffmpeg-tonemap-conforming.sh" >"$TMP/tonemap-standalone.log" 2>&1 \
  || fail "standalone tone-map script did not use Buildx with DOCKER_BUILDKIT=0"
grep -Eq '^buildx build --load .*--target ffmpeg-runtime ' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not load the Buildx image"
grep -Eq '^create --name beamfall-ffmpeg-tonemap-[0-9]+ .*beamfall-ffmpeg-runtime:tonemap-[0-9]+ /work/ffmpeg\.test ' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not create a container for the loaded image"
grep -Eq '^cp .*/\. beamfall-ffmpeg-tonemap-[0-9]+:/work$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not copy the test binary into /work"
grep -Eq '^start --attach beamfall-ffmpeg-tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not attach and start the container"
grep -Eq '^rm -f beamfall-ffmpeg-tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not clean up the created container"
grep -Eq '^image rm -f beamfall-ffmpeg-runtime:tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not clean up the loaded image"
if grep -Eq '(^| )(--volume|-v|--mount)([= ]|$)' "$TMP/tonemap-docker.log"; then
  fail "standalone script must stage ffmpeg.test via docker cp, not a host bind mount (CORE-0962)"
fi

# CORE-0962: a worktree under /private/tmp must succeed without host bind mounts
# (Colima mounts /private/tmp files as empty directories) and leave no scratch
# directory in the worktree.
(
  mkdir -p "$wt/tools/gate"
  cp "$ROOT/tools/gate/ffmpeg-tonemap-conforming.sh" "$wt/tools/gate/ffmpeg-tonemap-conforming.sh"
  : >"$wt/Dockerfile"
  : >"$TMP/tonemap-docker.log"
  PATH="$TMP/docker-bin:$PATH" MOCK_DOCKER=yes MOCK_DOCKER_LOG="$TMP/tonemap-docker.log" \
    "$wt/tools/gate/ffmpeg-tonemap-conforming.sh" >"$TMP/tonemap-standalone.log" 2>&1 \
    || fail "tone-map script failed from a worktree under $wt_base"
  if grep -Eq '(^| )(--volume|-v|--mount)([= ]|$)' "$TMP/tonemap-docker.log"; then
    fail "tone-map script used a host bind mount from $wt_base"
  fi
  grep -Eq '^cp .*/\. beamfall-ffmpeg-tonemap-[0-9]+:/work$' "$TMP/tonemap-docker.log" \
    || fail "tone-map script from $wt_base did not copy the test binary into /work"
  grep -Eq '^start --attach beamfall-ffmpeg-tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
    || fail "tone-map script from $wt_base did not start the container"
  if [ -n "$(find "$wt" -maxdepth 1 -name '.ffmpeg-tonemap.*')" ]; then
    fail "tone-map script left a staging directory inside the worktree"
  fi
)

# Non-zero exit from the container must propagate and still clean up.
: >"$TMP/tonemap-docker.log"
if PATH="$TMP/docker-bin:$PATH" MOCK_DOCKER=yes MOCK_DOCKER_START_RC=1 \
  MOCK_DOCKER_LOG="$TMP/tonemap-docker.log" \
  "$ROOT/tools/gate/ffmpeg-tonemap-conforming.sh" >"$TMP/tonemap-standalone.log" 2>&1; then
  fail "standalone tone-map script masked a failing container exit code"
fi
grep -Eq '^rm -f beamfall-ffmpeg-tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not clean up the container after a test failure"
grep -Eq '^image rm -f beamfall-ffmpeg-runtime:tonemap-[0-9]+$' "$TMP/tonemap-docker.log" \
  || fail "standalone script did not clean up the image after a test failure"

# The scope above is sound only while the conformance binary is built from
# internal/ffmpeg and its subpackages alone (with the tonemap_conformance tag
# the conformance script builds with; the scope glob internal/ffmpeg/* covers
# both): any other in-module package in its closure must be added to the
# tonemap scope.
tonemap_closure="$(cd "$ROOT" && GOWORK=off GOFLAGS=-mod=mod go list -deps -test -tags tonemap_conformance \
  -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./internal/ffmpeg)" \
  || fail "could not list the internal/ffmpeg test closure"
tonemap_foreign="$(grep '^github.com/beamfall/core/' <<<"$tonemap_closure" \
  | grep -Ev '^github.com/beamfall/core/internal/ffmpeg(/[^ ]+)?( |\.test$|$)' || true)"
[ -z "$tonemap_foreign" ] \
  || fail "internal/ffmpeg test closure left the tonemap scope; extend it: $tonemap_foreign"

# 1) clean tree at main: no changes -> scoped lane skips.
if probe script; then fail "clean tree at main must not match script scope"; fi

# Release mode makes every mandatory scope non-vacuous without a diff range.
( cd "$REPO" && . "$FUNCS" && GATE_MODE=release scope_matches script ) \
  || fail "clean release checkout must match script scope"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=release scope_matches cert ) \
  || fail "clean release checkout must match cert scope"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=release scope_matches web ) \
  || fail "clean release checkout must match web scope"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=release scope_matches webe2e ) \
  || fail "GATE_MODE=release must force the web UI E2E smoke step to run"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=release scope_matches contract ) \
  || fail "clean release checkout must match contract scope"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=normal GITHUB_WORKFLOW=release-gate scope_matches script ) \
  || fail "release workflow must force release scope"
( cd "$REPO" && . "$FUNCS" && GATE_MODE=normal GITHUB_WORKFLOW=release-gate scope_matches webe2e ) \
  || fail "release-gate workflow must force the web UI E2E smoke step to run"

# 2) committed-clean branch changing script/: lane must RUN (the RMAUD-10 fix).
git -C "$REPO" checkout -qb run/T1
echo x > "$REPO/script/foo.sh"
git -C "$REPO" add script/foo.sh
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm t1
probe script || fail "committed-clean branch changing script/ must match script scope"

# 2b) the release-workflow and race-prove regressions live in the script lane, so
# a workflow-only or Makefile-only change must be able to trigger it.
git -C "$REPO" checkout -q main
git -C "$REPO" checkout -qb run/T1-workflow
mkdir -p "$REPO/.github/workflows"
echo w > "$REPO/.github/workflows/release.yml"
git -C "$REPO" add .github/workflows/release.yml
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm t1-workflow
probe script || fail "workflow-only branch must match script scope"
if probe web; then fail "workflow-only branch must not match web scope"; fi

git -C "$REPO" checkout -q main
git -C "$REPO" checkout -qb run/T1-makefile
echo m > "$REPO/Makefile"
git -C "$REPO" add Makefile
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm t1-makefile
probe script || fail "Makefile-only branch must match script scope"

# 2c) checker input outside script/: a state-only contract-registry change must
# run the combined suite containing check_contract_registry_test.py.
git -C "$REPO" checkout -q main
git -C "$REPO" checkout -qb run/T1-contract
mkdir -p "$REPO/contracts"
echo '{}' > "$REPO/contracts/registry.json"
git -C "$REPO" add contracts/registry.json
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm t1-contract
probe script || fail "contract-registry-only branch must match script scope"
probe contract || fail "contract-registry-only branch must match contract scope"
echo mixed >> "$REPO/docs/note.md"
probe contract || fail "committed contract change must remain scoped with unrelated tracked dirt"
git -C "$REPO" checkout -q -- docs/note.md

for covered in \
  contracts/registry.json \
  internal/conformance/wire-contract-v2.2.0.json \
  internal/graph/schema.graphqls \
  tools/wire-contract/main.go \
  script/crossrepo-conformance.sh \
  script/crossrepo-conformance_pin_test.sh \
  script/crossrepo-conformance_interrupt_test.py \
  testing/release-gates/gate-commands.tsv \
  tools/gate/gate.sh \
  Makefile
do
  (
    cd "$REPO"
    . "$FUNCS"
    changed_paths() { printf '%s\n' "$covered"; }
    scope_matches contract
  ) || fail "contract input did not match contract scope: $covered"
done

if (
  cd "$REPO"
  . "$FUNCS"
  changed_paths() { printf '%s\n' internal/playback/session.go; }
  scope_matches contract
); then
  fail "unrelated Core path matched contract scope"
fi

# 2d) Root README is the one proven unrelated tracked state path.
git -C "$REPO" checkout -q main
git -C "$REPO" checkout -qb run/T1-readme
echo readme > "$REPO/README.md"
git -C "$REPO" add README.md
git -C "$REPO" -c user.name=t -c user.email=t@e.com commit -qm t1-readme
if probe script; then fail "README-only branch must not match script scope"; fi
if probe contract; then fail "README-only branch must not match contract scope"; fi
echo dirty >> "$REPO/contracts/registry.json"
probe contract || fail "dirty contract change must scope with unrelated committed change"
git -C "$REPO" checkout -q -- contracts/registry.json

git -C "$REPO" checkout -q run/T1

# 3) same branch: an unrelated scope still skips.
if probe web; then fail "script-only branch must not match web scope"; fi

# 4) dirty paths are unioned with committed branch paths.
echo y >> "$REPO/docs/note.md"
probe script || fail "committed script/ change must remain scoped with unrelated tracked dirt"
# Script dirt does too.
echo z >> "$REPO/script/foo.sh"
probe script || fail "dirty script/ change must match script scope"
git -C "$REPO" checkout -q -- script/foo.sh docs/note.md

# 5) untracked-only trees are CLEAN (git diff never saw untracked files): the
# committed branch changes still scope — leaf worktrees carry untracked
# .agent-evidence/* and must not regress to lane-skipping.
echo stray > "$REPO/untracked.txt"
probe script || fail "untracked-only tree must still scope committed script/ changes"
rm -f "$REPO/untracked.txt"

# 6) explicit pins stay authoritative over the clean-tree fallback, including
# valid empty and non-empty ranges.
base="$(git -C "$REPO" rev-parse main)"; head="$(git -C "$REPO" rev-parse HEAD)"
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA="$base" GATE_HEAD_SHA="$head" scope_matches script ) \
  || fail "explicit sha pins must scope the pinned range"
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA="$head" GATE_HEAD_SHA="$head" scope_matches script ) \
  && fail "identical pinned shas must not match any scope" || true

# 7) inherited CI pins cannot leak into local fallback probes.
( export GATE_BASE_SHA=missing GATE_HEAD_SHA=missing; probe script ) \
  || fail "local fallback must ignore inherited test-process pins"

# 8) first-push, missing, and partial explicit ranges fail open.
zero=0000000000000000000000000000000000000000
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA="$zero" GATE_HEAD_SHA="$head" scope_matches web ) \
  || fail "first-push zero base must fail open"
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA=missing GATE_HEAD_SHA="$head" scope_matches web ) \
  || fail "missing explicit commit must fail open"
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA="$base" scope_matches web ) \
  || fail "partial explicit range must fail open"

# 9) unrelated explicit and local-main ranges fail open.
unrelated="$(printf unrelated | git -C "$REPO" commit-tree "$(git -C "$REPO" rev-parse "$base^{tree}")")"
( cd "$REPO" && . "$FUNCS" && GATE_BASE_SHA="$unrelated" GATE_HEAD_SHA="$head" scope_matches web ) \
  || fail "unrelated explicit range must fail open"
git -C "$REPO" update-ref refs/heads/main "$unrelated"
probe web || fail "unrelated local main must fail open"
git -C "$REPO" update-ref refs/heads/main "$base"
git -C "$REPO" update-ref -d refs/heads/main
probe web || fail "missing local main must fail open"
git -C "$REPO" update-ref refs/heads/main "$base"

# 9b) CORE-0979: a local main that is only behind origin/main must not be the
# diff base (it drags main's own commits into the lane's scope); a missing or
# diverged origin/main keeps local main.
main_ref() { ( cd "$REPO" && . "$FUNCS" && gate_main_ref ); }
[ "$(main_ref)" = refs/heads/main ] || fail "missing origin/main must keep local main"
git -C "$REPO" update-ref refs/remotes/origin/main "$head"
[ "$(main_ref)" = refs/remotes/origin/main ] || fail "local main behind origin/main must use origin/main"
( cd "$REPO" && . "$FUNCS" && configure_race_short_scope && [ "$GATE_DIFF_BASE" = "$head" ] ) \
  || fail "race-short base must follow origin/main when local main is behind it"
git -C "$REPO" update-ref refs/remotes/origin/main "$unrelated"
[ "$(main_ref)" = refs/heads/main ] || fail "diverged origin/main must keep local main"
git -C "$REPO" update-ref -d refs/remotes/origin/main

# 10) endpoints are resolved once: moving a named base after resolution cannot
# turn a non-empty trusted range into an empty one.
git -C "$REPO" update-ref refs/heads/moving-base "$base"
git -C "$REPO" update-ref refs/heads/moving-head "$head"
(
  cd "$REPO" && . "$FUNCS"
  git() {
    local output
    output="$(command git "$@")" || return
    if [ "$1" = rev-parse ] && [ "${3:-}" = 'moving-head^{commit}' ]; then
      command git update-ref refs/heads/moving-base "$head"
    fi
    printf '%s\n' "$output"
  }
  GATE_BASE_SHA=moving-base GATE_HEAD_SHA=moving-head scope_matches script
) || fail "moving refs must be diffed by resolved commit ids"

# 11) a diff execution failure fails open.
(
  cd "$REPO" && . "$FUNCS"
  git() {
    if [ "$1" = diff ] && [ "$2" = --name-only ]; then return 9; fi
    command git "$@"
  }
  GATE_BASE_SHA="$base" GATE_HEAD_SHA="$head" scope_matches web
) || fail "revision diff failure must fail open"

: >"$TMP/remaining.ok"
}

# Freeze the graph commit before the other worker changes the embed input,
# module and refs. Copy .git too so neither worker can move the other's HEAD.
cp -R "$RACE_REPO" "$TMP/promoted-repo"
# The tone-map probe needs a real /private/tmp worktree on macOS. Its
# worker cannot run an EXIT trap when the process group is killed.
wt_base="$TMP"
if [ -d /private/tmp ] && [ -w /private/tmp ]; then
  wt_base=/private/tmp
fi
wt="$(mktemp -d "$wt_base/beamfall-tonemap-wt.XXXXXX")"
trap 'rm -rf "$TMP" "$wt"' EXIT

cancel_cases() {
  trap '' HUP INT TERM
  # race-test.sh owns additional process groups. Let its TERM/EXIT traps
  # retire them before the parent removes the repositories and scratch.
  kill -TERM %1 2>/dev/null || true
  kill -TERM %2 2>/dev/null || true
  wait
  for pid in "$promoted_pid" "$remaining_pid"; do
    [ -n "$pid" ] || continue
    while kill -0 -- "-$pid" 2>/dev/null; do sleep 0.05; done
  done
  exit 1
}
promoted_pid=
remaining_pid=
trap cancel_cases HUP INT TERM
# Give each worker a process group. Run outside conditionals to keep errexit
# active and require end markers even if Bash 3.2 exits zero on a shell abort.
set -m
promoted_cases & promoted_pid=$!
remaining_cases & remaining_pid=$!
rc=0
wait "$promoted_pid" || rc=1
wait "$remaining_pid" || rc=1
[ "$rc" = 0 ] && [ -f "$TMP/promoted.ok" ] && [ -f "$TMP/remaining.ok" ] || exit 1
echo "gate_scope_test: OK"
