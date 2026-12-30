#!/usr/bin/env bash
set -euo pipefail

unset RACE_SHORT_ORDINARY_TIMEOUT RACE_SHORT_ORDINARY_P

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RACE_TEST="$ROOT/script/race-test.sh"
RACE_TEST_TEST="$ROOT/script/race-test_test.sh"
RACE_SHORT_HOT_TESTS='^(TestEventStreamTerminatesOnDeviceRevocation|TestHLSPrecomputedRenditionGatesSegmentAndRange|TestCanDirectPlayRichProfile|TestPrecomputeConcurrentAdmissionNeverExceedsBudget|TestPrecomputeCancellationCleansStagingAndReleasesReservation|TestPrecomputeDiskFullCleansStagingAndReleasesReservation|TestPrecomputeRejectsIncompleteArtifactBeforePublication|TestPrecomputeRejectsPlaylistWithMissingReferencedSegment|TestPrecomputeReplacementFencesStalePublisher|TestPrecomputeInputGenerationChangeCannotPublish|TestPrecomputeAtomicPublicationRejectsReplacedInput|TestSweepPrecomputeResidueRecoversCrashWithoutDeletingReadyGeneration|TestScanJobHandlerYieldsCheckpointAndResumes|TestBootstrapRejectsConcurrentDoubleSubmit|TestRunShutdownCancelsBlockingJobAtDrainBound|TestRunShutdownLetsFastJobDrainWithoutCancellation|TestRunShutdownRepeatedlyJoinsWorkers|TestShutdownSequenceStopsClaimsBeforeCancelJoinCheckpointAndStoreClose|TestDrainBackgroundJobsDrainsQueueInOneTickWindow|TestJobClaimerStartupBacklogRunsImmediatelyAndCancels|TestIntegrationManagerDeactivateCancelsInFlightWorkerAndReports|TestScanScheduleSpecAbortsWhenSchedulerContextCanceled)$'
# Must match RACE_BUILD_FLAGS in race-test.sh: Beamfall code and the Go SQLite
# driver stay instrumented (CORE-4955).
RACE_FLAGS='-race -gcflags=modernc.org/sqlite/lib=-race=false -d=checkptr=0 -gcflags=modernc.org/libc=-d=checkptr=0 -gcflags=github.com/tetratelabs/wazero/internal/engine/wazevo/backend/...=-race=false -d=checkptr=0 -gcflags=github.com/tetratelabs/wazero/internal/engine/wazevo/ssa=-race=false -d=checkptr=0'
PROCESS_STARTUP_TIMEOUT_SECONDS=20
DRIVER_READY_TIMEOUT_SECONDS=$((PROCESS_STARTUP_TIMEOUT_SECONDS + 2))
CLEANUP_GRACE_SECONDS=4
INTERRUPTION_WATCHDOG_SECONDS=$((CLEANUP_GRACE_SECONDS * 3 + 3))
SELF_INTERRUPT_WATCHDOG_SECONDS=$((DRIVER_READY_TIMEOUT_SECONDS + CLEANUP_GRACE_SECONDS + 2))
CUT_WATCHDOG_SECONDS=$((PROCESS_STARTUP_TIMEOUT_SECONDS + CLEANUP_GRACE_SECONDS + 2))
TMP="$(mktemp -d "${RACE_FIXTURE_TMPDIR:-${TMPDIR:-/tmp}}/race-test-fixture.XXXXXX")"
ACTIVE_PIDS=()
ACTIVE_GROUPS=()

run_bash_in_owned_signal_session() {
  exec python3 -c '
import os
import signal
import sys

# A canonical gate supervisor can itself be an asynchronous shell child and
# therefore inherit SIGINT ignored. Define the target disposition explicitly
# before Bash starts: an ignored signal cannot be trapped later.
os.setsid()
signal.signal(signal.SIGINT, signal.SIG_DFL)
signal.signal(signal.SIGTERM, signal.SIG_DFL)
os.execv("/bin/bash", ["bash", *sys.argv[1:]])
' "$@"
}

register_active_pid() {
  ACTIVE_PIDS[${#ACTIVE_PIDS[@]}]="$1"
}

register_active_group() {
  local group="$1" active
  for active in "${ACTIVE_GROUPS[@]+"${ACTIVE_GROUPS[@]}"}"; do
    [[ "$active" != "$group" ]] || return 0
  done
  ACTIVE_GROUPS[${#ACTIVE_GROUPS[@]}]="$group"
}

unregister_active_pid() {
  local target="$1" active
  local kept=()
  for active in "${ACTIVE_PIDS[@]+"${ACTIVE_PIDS[@]}"}"; do
    [[ "$active" == "$target" ]] || kept[${#kept[@]}]="$active"
  done
  ACTIVE_PIDS=("${kept[@]+"${kept[@]}"}")
}

unregister_inactive_groups() {
  local group
  local kept=()
  for group in "${ACTIVE_GROUPS[@]+"${ACTIVE_GROUPS[@]}"}"; do
    if kill -0 -- "-$group" 2>/dev/null; then
      kept[${#kept[@]}]="$group"
    fi
  done
  ACTIVE_GROUPS=("${kept[@]+"${kept[@]}"}")
}

registered_groups_gone() {
  local group
  for group in "${ACTIVE_GROUPS[@]+"${ACTIVE_GROUPS[@]}"}"; do
    if kill -0 -- "-$group" 2>/dev/null; then
      return 1
    fi
  done
  return 0
}

wait_for_registered_groups() {
  local deadline=$((SECONDS + CLEANUP_GRACE_SECONDS))
  while ! registered_groups_gone && [[ "$SECONDS" -lt "$deadline" ]]; do
    sleep 0.05
  done
}

signal_registered_groups() {
  local signal="$1" group
  for group in "${ACTIVE_GROUPS[@]+"${ACTIVE_GROUPS[@]}"}"; do
    kill -"$signal" -- "-$group" 2>/dev/null || true
  done
}

record_cleanup_step() {
  [[ -z "${SELF_INTERRUPT_METADATA_DIR:-}" ]] || \
    printf '%s\n' "$1" >>"$SELF_INTERRUPT_METADATA_DIR/cleanup-trace"
}

cleanup_active_processes() {
  local pid
  local pids=("${ACTIVE_PIDS[@]+"${ACTIVE_PIDS[@]}"}")

  record_cleanup_step start
  signal_registered_groups TERM
  signal_registered_groups CONT
  record_cleanup_step term-cont
  wait_for_registered_groups
  record_cleanup_step grace-complete
  signal_registered_groups KILL
  record_cleanup_step kill
  for pid in "${pids[@]+"${pids[@]}"}"; do
    record_cleanup_step "wait-$pid"
    wait "$pid" 2>/dev/null || true
    record_cleanup_step "reaped-$pid"
    unregister_active_pid "$pid"
  done
  wait_for_registered_groups
  unregister_inactive_groups
  record_cleanup_step complete
}

cleanup() {
  local status=$?
  trap - EXIT
  trap '' INT TERM
  cleanup_active_processes
  rm -rf "$TMP"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [[ -n "${SELF_INTERRUPT_METADATA_DIR:-}" ]]; then
  printf '%s\n' "$TMP" >"$SELF_INTERRUPT_METADATA_DIR/temp-tree"
fi

PASS=0
FAIL=0

PRODUCTION_HOT_TESTS="$(awk -F"'" '$1 == "RACE_SHORT_HOT_TESTS=" {print $2; exit}' "$RACE_TEST")"
if [[ "$PRODUCTION_HOT_TESTS" != "$RACE_SHORT_HOT_TESTS" ]]; then
  echo "FAIL race-test fixture hot selector drifted from production" >&2
  ((FAIL++)) || true
else
  ((PASS++)) || true
fi

assert_exit_eq() {
  local got="$1" want="$2" name="$3"
  if [[ "$got" -ne "$want" ]]; then
    echo "FAIL $name expected=$want got=$got" >&2
    ((FAIL++)) || true
    return 1
  fi
  ((PASS++)) || true
  return 0
}

assert_jsonl() {
  local evidence="$1" status="$2" name="$3"
  if [[ ! -f "$evidence" ]]; then
    echo "FAIL $name missing $evidence" >&2
    ((FAIL++)) || true
    return 1
  fi
  if ! python3 - "$evidence" "$status" <<'PY'
import json
import sys

path = sys.argv[1]
want_status = sys.argv[2]

lines = [line for line in open(path, encoding="utf-8") if line.strip()]
if not lines:
    raise SystemExit(1)
rec = json.loads(lines[0])
if rec.get("status") != want_status:
    raise SystemExit(1)
for key in ("package", "elapsed_seconds", "cached"):
    if key not in rec:
        raise SystemExit(1)
PY
  then
    echo "FAIL $name invalid JSONL payload" >&2
    ((FAIL++)) || true
    return 1
  fi
  ((PASS++)) || true
}

assert_discovery_json() {
  local evidence="$1" status="$2" discovered="$3" runnable="$4" name="$5"
  if [[ ! -f "$evidence" ]]; then
    echo "FAIL $name missing $evidence" >&2
    ((FAIL++)) || true
    return 1
  fi
  if ! python3 - "$evidence" "$status" "$discovered" "$runnable" <<'PY'
import json
import sys

path, status, discovered, runnable = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    rec = json.load(f)
if rec.get("go_list_status") != int(status):
    raise SystemExit(1)
want_discovered = json.loads(discovered)
want_runnable = json.loads(runnable)
if rec.get("discovered_count") != len(want_discovered):
    raise SystemExit(1)
if rec.get("runnable_count") != len(want_runnable):
    raise SystemExit(1)
if rec.get("discovered_packages") != want_discovered:
    raise SystemExit(1)
if rec.get("runnable_packages") != want_runnable:
    raise SystemExit(1)
PY
  then
    echo "FAIL $name invalid discovery JSON payload" >&2
    ((FAIL++)) || true
    return 1
  fi
  ((PASS++)) || true
}

assert_file_eq() {
  local path="$1" expected="$2" name="$3"
  local actual=""
  [[ ! -f "$path" ]] || actual="$(<"$path")"
  if [[ "$actual" != "$expected" ]]; then
    echo "FAIL $name" >&2
    printf 'expected: %s\nactual:   %s\n' "$expected" "$actual" >&2
    ((FAIL++)) || true
    return 1
  fi
  ((PASS++)) || true
}

assert_process_gone() {
  local target="$1" name="$2"
  local attempts=0
  while kill -0 -- "$target" 2>/dev/null && [[ "$attempts" -lt 200 ]]; do
    sleep 0.01
    attempts=$((attempts + 1))
  done
  if kill -0 -- "$target" 2>/dev/null; then
    echo "FAIL $name remains: $target" >&2
    ((FAIL++)) || true
    return 1
  fi
  ((PASS++)) || true
}

make_fake_go() {
  local target="$1"
  mkdir -p "$target"
  cat > "$target/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "env" ]]; then
  shift
  if [[ "${1:-}" == "CC" ]]; then
    echo "${GO_STUB_CC:-sh}"
  else
    echo ""
  fi
  exit 0
fi

if [[ "${1:-}" == "list" ]]; then
  case "${GO_LIST_MODE:-pass}" in
    full-lanes)
      printf '%s\n' github.com/beamfall/core/internal/{app,graph,store,web}
      exit 0
      ;;
    pass)
      echo "example.com/beamfall/core/internal/racefixture"
      echo "github.com/beamfall/core/internal/app"
      echo "github.com/beamfall/core/internal/server"
      echo "github.com/beamfall/core/internal/graph"
      exit 0
      ;;
    fail)
      echo "go list fixture failure" >&2
      exit 17
      ;;
    empty)
      exit 0
      ;;
    whitespace)
      printf '  \n\t\n'
      exit 0
      ;;
    excluded)
      echo "github.com/beamfall/core/internal/graph"
      exit 0
      ;;
  esac
fi

if [[ "${1:-}" == "test" ]]; then
  if [[ " $* " == *" -list "* ]]; then
    if [[ -n "${GO_TEST_LIST_ARGS_FILE:-}" ]]; then
      printf '%s\n' "$*" >>"$GO_TEST_LIST_ARGS_FILE"
    fi
    if [[ "${GO_LIST_MODE:-pass}" != empty ]]; then
      printf '%s\n' TestDelta TestEcho TestBravo FuzzCodec TestAlpha ExampleStore TestCharlie
    fi
    exit 0
  fi
  phase=ordinary
  [[ " $* " != *" -run "* ]] || phase=focused
  [[ " $* " != *" -p 1 "* ]] || phase=promoted
  if [[ -n "${GO_TEST_ARGS_FILE:-}" ]]; then
    printf '%s\n' "$*" >>"$GO_TEST_ARGS_FILE"
  fi
  if [[ -n "${GO_TEST_LEADER_PID_FILE:-}" && \
        ( -z "${GO_TEST_PROCESS_PHASE:-}" || "${GO_TEST_PROCESS_PHASE}" == "$phase" ) ]]; then
    echo "$$" >"$GO_TEST_LEADER_PID_FILE"
    trap '' INT TERM
    (
      trap '' INT TERM
      while :; do
        sleep 300
      done
    ) &
    descendant_pid=$!
    echo "$descendant_pid" >"$GO_TEST_DESCENDANT_PID_FILE"
    if [[ "${GO_TEST_LEADER_EXITS:-0}" != "1" ]]; then
      while :; do
        wait "$descendant_pid" || true
      done
    fi
  fi
  cat <<JSON
{"Time":"2026-01-01T00:00:00Z","Action":"output","Package":"example.com/beamfall/core/internal/racefixture","Output":"=== RUN   TestFixture\n"}
JSON
  if [[ "${GO_EXIT_CODE:-0}" == "0" ]]; then
    cat <<JSON
{"Time":"2026-01-01T00:00:00Z","Action":"pass","Package":"example.com/beamfall/core/internal/racefixture","Elapsed":0.001,"Cached":true}
JSON
  else
    cat <<JSON
{"Time":"2026-01-01T00:00:00Z","Action":"output","Package":"example.com/beamfall/core/internal/racefixture","Output":"FAIL\texample.com/beamfall/core/internal/racefixture\n"}
{"Time":"2026-01-01T00:00:00Z","Action":"fail","Package":"example.com/beamfall/core/internal/racefixture","Elapsed":0.002}
JSON
  fi
  exit "${GO_EXIT_CODE:-0}"
fi

echo "unsupported go call: $*" >&2
exit 1
EOF
  chmod +x "$target/go"
}

run_leader_exit_descendant_case() {
  local name="timeout-leader-exit-descendant-retired"
  local case_dir="$TMP/$name"
  local fake_go_dir="$TMP/fake-go-$name"
  local leader_pid_file="$case_dir/leader.pid"
  local descendant_pid_file="$case_dir/descendant.pid"
  mkdir -p "$case_dir/evidence"
  make_fake_go "$fake_go_dir"

  PATH="$fake_go_dir:$PATH" \
    GO_STUB_CC=sh \
    GO_TEST_LEADER_PID_FILE="$leader_pid_file" \
    GO_TEST_DESCENDANT_PID_FILE="$descendant_pid_file" \
    GO_TEST_PROCESS_PHASE=ordinary \
    GO_TEST_LEADER_EXITS=1 \
    GO_EXIT_CODE=1 \
    AGENT_EVIDENCE_DIR="$case_dir/evidence" \
    run_bash_in_owned_signal_session "$RACE_TEST" short \
      >"$case_dir/output.txt" 2>"$case_dir/error.txt" &
  local cut_pid=$!
  register_active_pid "$cut_pid"
  register_active_group "$cut_pid"

  set -m
  (
    sleep "$CUT_WATCHDOG_SECONDS"
    kill -KILL -- "-$cut_pid" 2>/dev/null || true
    if [[ -s "$leader_pid_file" ]]; then
      kill -KILL -- "-$(<"$leader_pid_file")" 2>/dev/null || true
    fi
  ) &
  local watchdog_pid=$!
  register_active_pid "$watchdog_pid"
  register_active_group "$watchdog_pid"
  set +m

  local startup_deadline=$((SECONDS + PROCESS_STARTUP_TIMEOUT_SECONDS))
  while [[ ! -s "$leader_pid_file" && "$SECONDS" -lt "$startup_deadline" ]] \
    && kill -0 "$cut_pid" 2>/dev/null; do
    sleep 0.05
  done
  if [[ -s "$leader_pid_file" ]]; then
    register_active_group "$(<"$leader_pid_file")"
  fi

  local status=0
  wait "$cut_pid" || status=$?
  unregister_active_pid "$cut_pid"
  unregister_inactive_groups
  kill -TERM -- "-$watchdog_pid" 2>/dev/null || true
  wait "$watchdog_pid" 2>/dev/null || true
  unregister_active_pid "$watchdog_pid"
  unregister_inactive_groups

  assert_exit_eq "$status" 1 "$name (exit status)"
  if [[ ! -s "$leader_pid_file" || ! -s "$descendant_pid_file" ]]; then
    echo "FAIL $name process tree did not start" >&2
    ((FAIL++)) || true
    return
  fi
  assert_process_gone "$(<"$leader_pid_file")" "$name (leader)"
  assert_process_gone "$(<"$descendant_pid_file")" "$name (descendant)"
  assert_process_gone "-$(<"$leader_pid_file")" "$name (process group)"
}

run_case() {
  local name="$1" expected_exit="$2" expected_pkg_status="$3"
  local case_dir="$TMP/$name"
  mkdir -p "$case_dir/evidence"

  local fake_go_dir="$TMP/fake-go-$name"
  make_fake_go "$fake_go_dir"

  local output="$case_dir/output.txt" err="$case_dir/error.txt" evidence="$case_dir/evidence"
  local args_file="$case_dir/go-test-args.txt"
  local status=0
  if PATH="$fake_go_dir:$PATH" \
    GO_EXIT_CODE="$expected_exit" \
    GO_STUB_CC="sh" \
    GO_TEST_ARGS_FILE="$args_file" \
    AGENT_EVIDENCE_DIR="$evidence" \
    bash "$RACE_TEST" short >"$output" 2>"$err"; then
    status=0
  else
    status=$?
  fi
  if [[ "$status" -ne "$expected_exit" ]]; then
    cat "$err" >&2
  fi
  assert_exit_eq "$status" "$expected_exit" "$name (exit status)"
  assert_jsonl "$evidence/race-short-packages.jsonl" "$expected_pkg_status" "$name (evidence)"
  assert_discovery_json "$evidence/race-short-discovery.json" 0 \
    '["example.com/beamfall/core/internal/racefixture","github.com/beamfall/core/internal/app","github.com/beamfall/core/internal/server","github.com/beamfall/core/internal/graph"]' \
    '["example.com/beamfall/core/internal/racefixture","github.com/beamfall/core/internal/app","github.com/beamfall/core/internal/server"]' \
    "$name (discovery evidence)"
  assert_file_eq "$args_file" \
    $'test '"$RACE_FLAGS"$' -short -count=1 -p 4 -parallel 2 -test.timeout=1800s -json example.com/beamfall/core/internal/racefixture\ntest '"$RACE_FLAGS"$' -short -count=1 -p 4 -parallel 2 -test.timeout=600s -run '"$RACE_SHORT_HOT_TESTS"$' -json github.com/beamfall/core/internal/app github.com/beamfall/core/internal/server' \
    "$name (go test arguments)"

  if [[ "$expected_exit" != "0" ]]; then
    if ! grep -q 'FAIL' "$err"; then
      echo "FAIL $name no FAIL text in error output" >&2
      ((FAIL++)) || true
    else
      ((PASS++)) || true
    fi
  fi
}

run_discovery_failure_case() {
  local name="$1" list_mode="$2" expected_exit="$3" expected_discovered="$4" message="$5"
  local expected_list_status=0
  [[ "$list_mode" == "fail" ]] && expected_list_status="$expected_exit"
  local case_dir="$TMP/$name"
  mkdir -p "$case_dir/evidence"

  local fake_go_dir="$TMP/fake-go-$name"
  make_fake_go "$fake_go_dir"

  local output="$case_dir/output.txt" err="$case_dir/error.txt" evidence="$case_dir/evidence"
  local status=0
  if PATH="$fake_go_dir:$PATH" \
    GO_LIST_MODE="$list_mode" \
    GO_STUB_CC="sh" \
    AGENT_EVIDENCE_DIR="$evidence" \
    bash "$RACE_TEST" short >"$output" 2>"$err"; then
    status=0
  else
    status=$?
  fi
  if [[ "$status" -ne "$expected_exit" ]]; then
    cat "$err" >&2
  fi
  assert_exit_eq "$status" "$expected_exit" "$name (exit status)"
  local discovered_json='[]'
  [[ "$expected_discovered" == "1" ]] && discovered_json='["github.com/beamfall/core/internal/graph"]'
  assert_discovery_json "$evidence/race-short-discovery.json" "$expected_list_status" "$discovered_json" '[]' "$name (discovery evidence)"
  if ! grep -q "$message" "$err"; then
    echo "FAIL $name missing diagnostic: $message" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

# Builds a module whose diff has one ordinary package (foo) and two promoted
# packages (graph, playback); writes the base commit to <repo>.base.
make_promoted_repo() { # <repo>
  local repo="$1"
  mkdir -p "$repo/script" "$repo/internal/foo" "$repo/internal/app" \
    "$repo/internal/graph" "$repo/internal/playback"
  cp "$RACE_TEST" "$repo/script/race-test.sh"
  chmod +x "$repo/script/race-test.sh"
  cat >"$repo/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
  cat >"$repo/internal/foo/foo.go" <<'EOF'
package foo

func Value() int { return 1 }
EOF
  cat >"$repo/internal/app/app.go" <<'EOF'
package app

import "github.com/beamfall/core/internal/foo"

func Value() int { return foo.Value() }
EOF
  cat >"$repo/internal/graph/graph.go" <<'EOF'
package graph

func Value() int { return 1 }
EOF
  cat >"$repo/internal/playback/playback.go" <<'EOF'
package playback

func Value() int { return 1 }
EOF
  git -C "$repo" init -qb main
  git -C "$repo" add .
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm base
  git -C "$repo" rev-parse HEAD >"$repo.base"
  printf '\n// direct change\n' >>"$repo/internal/foo/foo.go"
  printf '\n// direct change\n' >>"$repo/internal/graph/graph.go"
  printf '\n// direct change\n' >>"$repo/internal/playback/playback.go"
  git -C "$repo" add internal/foo/foo.go internal/graph/graph.go \
    internal/playback/playback.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm changed

}

run_promoted_phase_case() {
  local name="$1" ordinary_exit="$2" promoted_exit="$3" focused_exit="$4"
  local parser_exit="$5" expected_exit="$6"
  local case_dir="$TMP/$name" repo="$TMP/$name-repo"
  local shim="$TMP/$name-shim" evidence="$case_dir/evidence"
  local args_file="$case_dir/go-test-args.txt" parser_marker="$case_dir/parser-ran"
  mkdir -p "$case_dir" "$evidence" "$shim"
  make_promoted_repo "$repo"
  local base
  base="$(<"$repo.base")"

  cat >"$shim/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" != test ]]; then
  exec "$REAL_GO" "$@"
fi
status="${GO_ORDINARY_EXIT:-0}"
if [[ " $* " == *" -p 1 "* ]]; then
  status="${GO_PROMOTED_EXIT:-0}"
elif [[ " $* " == *" -run "* ]]; then
  status="${GO_FOCUSED_EXIT:-0}"
fi
printf '%s\n' "$*" >>"$GO_TEST_ARGS_FILE"
if [[ "$status" -eq 0 ]]; then
  action=pass
else
  action=fail
fi
for package in "$@"; do
  case "$package" in
    github.com/beamfall/core/internal/*)
      printf '{"Action":"%s","Package":"%s","Elapsed":0.001}\n' "$action" "$package"
      ;;
  esac
done
exit "$status"
EOF
  chmod +x "$shim/go"
  cat >"$shim/python3" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == */parser.py ]]; then
  : >"$PARSER_MARKER"
  if [[ "${PARSER_EXIT_CODE:-0}" -ne 0 ]]; then
    exit "$PARSER_EXIT_CODE"
  fi
fi
exec "$REAL_PYTHON" "$@"
EOF
  chmod +x "$shim/python3"

  local status=0 real_go real_python
  real_go="$(command -v go)"
  real_python="$(command -v python3)"
  if ( cd "$repo" && \
    PATH="$shim:$PATH" \
    REAL_GO="$real_go" \
    REAL_PYTHON="$real_python" \
    GO_TEST_ARGS_FILE="$args_file" \
    GO_ORDINARY_EXIT="$ordinary_exit" \
    GO_PROMOTED_EXIT="$promoted_exit" \
    GO_FOCUSED_EXIT="$focused_exit" \
    PARSER_EXIT_CODE="$parser_exit" \
    PARSER_MARKER="$parser_marker" \
    AGENT_EVIDENCE_DIR="$evidence" \
    RACE_SHORT_PROMOTED_SHARDS=1 \
    GATE_DIFF_BASE="$base" GATE_DIFF_HEAD=HEAD \
    script/race-test.sh short >"$case_dir/output.txt" 2>"$case_dir/error.txt" ); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" "$expected_exit" "$name (phase precedence)"
  LC_ALL=C sort -o "$args_file" "$args_file"
  assert_file_eq "$args_file" \
    $'test '"$RACE_FLAGS"$' -short -count=1 -p 1 -parallel 2 -test.timeout=3600s -json github.com/beamfall/core/internal/graph github.com/beamfall/core/internal/playback\ntest '"$RACE_FLAGS"$' -short -count=1 -p 4 -parallel 2 -test.timeout=1800s -json github.com/beamfall/core/internal/foo\ntest '"$RACE_FLAGS"$' -short -count=1 -p 4 -parallel 2 -test.timeout=600s -run '"$RACE_SHORT_HOT_TESTS"$' -json github.com/beamfall/core/internal/app' \
    "$name (all phase arguments)"
  if [[ ! -f "$parser_marker" ]]; then
    echo "FAIL $name parser phase did not execute" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
  if [[ "$parser_exit" -eq 0 ]]; then
    if ! python3 - "$evidence/race-short-packages.jsonl" \
      "$ordinary_exit" "$promoted_exit" "$focused_exit" <<'PY'
import json
import sys

path = sys.argv[1]
codes = [int(value) for value in sys.argv[2:]]
expected = {
    "github.com/beamfall/core/internal/foo": "pass" if codes[0] == 0 else "fail",
    "github.com/beamfall/core/internal/graph": "pass" if codes[1] == 0 else "fail",
    "github.com/beamfall/core/internal/playback": "pass" if codes[1] == 0 else "fail",
    "github.com/beamfall/core/internal/app": "pass" if codes[2] == 0 else "fail",
}
records = [json.loads(line) for line in open(path, encoding="utf-8") if line.strip()]
actual = {record["package"]: record["status"] for record in records}
if actual != expected:
    raise SystemExit(f"phase evidence mismatch: expected={expected!r} actual={actual!r}")
PY
    then
      echo "FAIL $name package evidence did not include every phase" >&2
      ((FAIL++)) || true
    else
      ((PASS++)) || true
    fi
  fi
}

# Diff scope against a real module: <name> <change> <scope> <changed> <reason>
# <go-test-args>. <change> is web-src, embed-edit, embed-delete or go-mod.
run_diff_scope_case() {
  local name="$1" change="$2" want_scope="$3" want_changed="$4"
  local want_reason="$5" want_args="$6"
  local case_dir="$TMP/$name" repo="$TMP/$name-repo"
  local shim="$TMP/$name-shim" evidence="$case_dir/evidence"
  local args_file="$case_dir/go-test-args.txt" apt_file="$case_dir/apt-args.txt"
  mkdir -p "$case_dir" "$evidence" "$shim" "$repo/script" "$repo/openspec" \
    "$repo/internal/web/app-dist" "$repo/internal/web/app/src" \
    "$repo/internal/consumer" "$repo/internal/other"
  cp "$RACE_TEST" "$repo/script/race-test.sh"
  chmod +x "$repo/script/race-test.sh"
  cat >"$repo/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
  cat >"$repo/internal/web/web.go" <<'EOF'
package web

import "embed"

//go:embed app-dist
var appFS embed.FS

func Assets() embed.FS { return appFS }
EOF
  cat >"$repo/internal/consumer/consumer.go" <<'EOF'
package consumer

import "github.com/beamfall/core/internal/web"

func Value() any { return web.Assets() }
EOF
  cat >"$repo/internal/other/other.go" <<'EOF'
package other

func Value() int { return 1 }
EOF
  printf '<html></html>\n' >"$repo/internal/web/app-dist/index.html"
  printf 'extra\n' >"$repo/internal/web/app-dist/extra.txt"
  printf 'export {}\n' >"$repo/internal/web/app/src/main.ts"
  printf '# spec\n' >"$repo/openspec/spec.md"
  git -C "$repo" init -qb main
  git -C "$repo" add .
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm base
  local base
  base="$(git -C "$repo" rev-parse HEAD)"
  case "$change" in
    web-src)
      printf 'export const x = 1\n' >>"$repo/internal/web/app/src/main.ts"
      printf 'more\n' >>"$repo/openspec/spec.md"
      ;;
    embed-edit) printf '<p></p>\n' >>"$repo/internal/web/app-dist/index.html" ;;
    embed-delete) rm "$repo/internal/web/app-dist/extra.txt" ;;
    go-mod) printf '\n' >>"$repo/go.mod" ;;
  esac
  git -C "$repo" add -A
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm changed

  cat >"$shim/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" != test ]]; then
  exec "$REAL_GO" "$@"
fi
printf '%s\n' "$*" >>"$GO_TEST_ARGS_FILE"
for package in "$@"; do
  case "$package" in
    github.com/beamfall/core/internal/*)
      printf '{"Action":"pass","Package":"%s","Elapsed":0.001}\n' "$package"
      ;;
  esac
done
EOF
  chmod +x "$shim/go"
  cat >"$shim/sudo" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$RACE_APT_ARGS"
EOF
  chmod +x "$shim/sudo"

  local status=0 real_go
  real_go="$(command -v go)"
  if ( cd "$repo" && \
    PATH="$shim:$PATH" \
    REAL_GO="$real_go" \
    GOWORK=off \
    GO_TEST_ARGS_FILE="$args_file" \
    RACE_SHORT_INSTALL_FFMPEG=1 RACE_APT_ARGS="$apt_file" \
    AGENT_EVIDENCE_DIR="$evidence" \
    GATE_DIFF_BASE="$base" GATE_DIFF_HEAD=HEAD \
    script/race-test.sh short >"$case_dir/output.txt" 2>"$case_dir/error.txt" ); then
    status=0
  else
    status=$?
  fi
  if [[ "$status" -ne 0 ]]; then
    cat "$case_dir/error.txt" >&2
  fi
  assert_exit_eq "$status" 0 "$name (exit status)"
  if [[ -n "$want_args" ]]; then
    assert_file_eq "$apt_file" \
      $'apt-get update -qq\napt-get install -y --no-install-recommends ffmpeg' \
      "$name (FFmpeg provisioned)"
  elif [[ -e "$apt_file" ]]; then
    echo "FAIL $name provisioned FFmpeg with no runnable packages" >&2
    ((FAIL++)) || true
  fi
  if ! python3 - "$evidence/race-short-discovery.json" "$want_scope" \
    "$want_changed" "$want_reason" <<'PY'
import json
import sys

path, scope, changed, reason = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    rec = json.load(f)
want = {
    "scope": scope,
    "changed_packages": json.loads(changed),
    "fallback_reason": reason or None,
}
got = {key: rec.get(key) for key in want}
if got != want:
    raise SystemExit(f"discovery mismatch: expected={want!r} actual={got!r}")
PY
  then
    echo "FAIL $name (discovery scope and reason)" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
  assert_file_eq "$args_file" "$want_args" "$name (go test arguments)"
}

run_interruption_case() {
  local signal="$1" expected_status="$2"
  local name="interrupted-$signal"
  local case_dir="$TMP/$name"
  local fake_go_dir="$TMP/fake-go-$name"
  local temp_root="$case_dir/tmp"
  local leader_pid_file="$case_dir/leader.pid"
  local descendant_pid_file="$case_dir/descendant.pid"
  mkdir -p "$case_dir/evidence" "$temp_root"
  make_fake_go "$fake_go_dir"

  PATH="$fake_go_dir:$PATH" \
    GO_STUB_CC="sh" \
    GO_TEST_LEADER_PID_FILE="$leader_pid_file" \
    GO_TEST_DESCENDANT_PID_FILE="$descendant_pid_file" \
    TMPDIR="$temp_root" \
    AGENT_EVIDENCE_DIR="$case_dir/evidence" \
    run_bash_in_owned_signal_session "$RACE_TEST" short \
      >"$case_dir/output.txt" 2>"$case_dir/error.txt" &
  local race_pid=$!
  register_active_pid "$race_pid"
  register_active_group "$race_pid"

  local startup_deadline=$((SECONDS + PROCESS_STARTUP_TIMEOUT_SECONDS))
  while [[ ! -s "$leader_pid_file" || ! -s "$descendant_pid_file" ]] && [[ "$SECONDS" -lt "$startup_deadline" ]]; do
    sleep 0.05
  done
  if [[ ! -s "$leader_pid_file" || ! -s "$descendant_pid_file" ]]; then
    echo "FAIL $name process tree did not start" >&2
    cat "$case_dir/error.txt" >&2
    cat "$case_dir/output.txt" >&2
    ((FAIL++)) || true
    if [[ -s "$leader_pid_file" ]]; then
      register_active_group "$(<"$leader_pid_file")"
    fi
    cleanup_active_processes
    return
  fi

  local leader_pid descendant_pid watchdog_pid
  leader_pid="$(<"$leader_pid_file")"
  descendant_pid="$(<"$descendant_pid_file")"
  register_active_group "$leader_pid"
  if [[ -n "${SELF_INTERRUPT_METADATA_DIR:-}" ]]; then
    printf '%s\n' "$race_pid" >"$SELF_INTERRUPT_METADATA_DIR/race.pid"
    printf '%s\n' "$leader_pid" >"$SELF_INTERRUPT_METADATA_DIR/leader.pid"
    printf '%s\n' "$descendant_pid" >"$SELF_INTERRUPT_METADATA_DIR/descendant.pid"
    : >"$SELF_INTERRUPT_METADATA_DIR/watchdog.pid"
    : >"$SELF_INTERRUPT_METADATA_DIR/ready"
    kill -STOP -- "-$race_pid"
    while :; do
      sleep 0.05
    done
  fi
  set -m
  (
    sleep "$INTERRUPTION_WATCHDOG_SECONDS"
    kill -KILL -- "-$race_pid" 2>/dev/null || true
    kill -KILL -- "-$leader_pid" 2>/dev/null || true
  ) &
  watchdog_pid=$!
  register_active_pid "$watchdog_pid"
  register_active_group "$watchdog_pid"
  if [[ -n "${SELF_INTERRUPT_METADATA_DIR:-}" ]]; then
    printf '%s\n' "$watchdog_pid" >"$SELF_INTERRUPT_METADATA_DIR/watchdog.pid"
  fi
  set +m

  kill -"$signal" -- "-$race_pid"
  sleep 0.1
  kill -"$signal" -- "-$race_pid"
  local status=0
  wait "$race_pid" || status=$?
  unregister_active_pid "$race_pid"
  unregister_inactive_groups
  kill -TERM -- "-$watchdog_pid" 2>/dev/null || true
  wait "$watchdog_pid" 2>/dev/null || true
  unregister_active_pid "$watchdog_pid"
  unregister_inactive_groups

  assert_exit_eq "$status" "$expected_status" "$name (exit status)"
  assert_process_gone "$leader_pid" "$name (leader)"
  assert_process_gone "$descendant_pid" "$name (descendant)"
  assert_process_gone "-$leader_pid" "$name (process group)"
  unregister_inactive_groups
  if compgen -G "$temp_root/race-test.*" >/dev/null; then
    echo "FAIL $name temporary residue remains" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

# Interrupting race-short while the ordinary and promoted phases overlap must
# retire both owned process groups and their signal-ignoring descendants.
run_overlap_interruption_case() {
  local signal="$1" expected_status="$2"
  local name="overlap-interrupted-$signal"
  local case_dir="$TMP/$name" repo="$TMP/$name-repo" shim="$TMP/$name-shim"
  local pid_dir="$case_dir/pids" temp_root="$case_dir/tmp"
  mkdir -p "$case_dir/evidence" "$shim" "$pid_dir" "$temp_root"
  make_promoted_repo "$repo"
  local base
  base="$(<"$repo.base")"
  cat >"$shim/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" != test ]]; then
  exec "$REAL_GO" "$@"
fi
phase=ordinary
[[ " $* " != *" -p 1 "* ]] || phase=promoted
trap '' INT TERM
( trap '' INT TERM; while :; do sleep 300; done ) &
echo "$!" >"$PID_DIR/$phase.descendant"
echo "$$" >"$PID_DIR/$phase.leader"
while :; do wait || true; done
EOF
  chmod +x "$shim/go"
  local real_go
  real_go="$(command -v go)"
  ( cd "$repo" && PATH="$shim:$PATH" REAL_GO="$real_go" PID_DIR="$pid_dir" \
    TMPDIR="$temp_root" AGENT_EVIDENCE_DIR="$case_dir/evidence" \
    RACE_SHORT_PROMOTED_SHARDS=1 GATE_DIFF_BASE="$base" GATE_DIFF_HEAD=HEAD \
    run_bash_in_owned_signal_session script/race-test.sh short \
      >"$case_dir/output.txt" 2>"$case_dir/error.txt" ) &
  local race_pid=$!
  register_active_pid "$race_pid"
  register_active_group "$race_pid"
  local files=(ordinary.leader ordinary.descendant promoted.leader promoted.descendant)
  local deadline=$((SECONDS + PROCESS_STARTUP_TIMEOUT_SECONDS)) ready=0 f
  while [[ "$SECONDS" -lt "$deadline" ]]; do
    ready=1
    for f in "${files[@]}"; do [[ -s "$pid_dir/$f" ]] || ready=0; done
    [[ "$ready" -eq 0 ]] || break
    sleep 0.05
  done
  for f in ordinary.leader promoted.leader; do
    [[ ! -s "$pid_dir/$f" ]] || register_active_group "$(<"$pid_dir/$f")"
  done
  if [[ "$ready" -ne 1 ]]; then
    echo "FAIL $name both phases did not start concurrently" >&2
    cat "$case_dir/error.txt" >&2
    ((FAIL++)) || true
    cleanup_active_processes
    return
  fi
  kill -"$signal" -- "-$race_pid" 2>/dev/null || true
  local status=0
  wait "$race_pid" || status=$?
  unregister_active_pid "$race_pid"
  unregister_inactive_groups
  assert_exit_eq "$status" "$expected_status" "$name (exit status)"
  for f in "${files[@]}"; do
    assert_process_gone "$(<"$pid_dir/$f")" "$name ($f)"
  done
  assert_process_gone "-$(<"$pid_dir/ordinary.leader")" "$name (ordinary group)"
  assert_process_gone "-$(<"$pid_dir/promoted.leader")" "$name (promoted group)"
  cleanup_active_processes
}

run_fixture_self_interruption_case() {
  local signal="$1" expected_status="$2"
  local name="fixture-interrupted-$signal"
  local case_dir="$TMP/$name"
  local metadata="$case_dir/metadata"
  local temp_root="$case_dir/temp-root"
  mkdir -p "$metadata" "$temp_root"

  SELF_INTERRUPT_METADATA_DIR="$metadata" \
    RACE_FIXTURE_TMPDIR="$temp_root" \
    run_bash_in_owned_signal_session "$RACE_TEST_TEST" self-interruption-target \
      >"$case_dir/output.txt" 2>"$case_dir/error.txt" &
  local suite_pid=$!
  register_active_pid "$suite_pid"
  register_active_group "$suite_pid"

  set -m
  (
    sleep "$SELF_INTERRUPT_WATCHDOG_SECONDS"
    kill -KILL -- "-$suite_pid" 2>/dev/null || true
    if [[ -s "$metadata/race.pid" ]]; then
      kill -KILL -- "-$(<"$metadata/race.pid")" 2>/dev/null || true
    fi
    if [[ -s "$metadata/leader.pid" ]]; then
      kill -KILL -- "-$(<"$metadata/leader.pid")" 2>/dev/null || true
    fi
    if [[ -s "$metadata/watchdog.pid" ]]; then
      kill -KILL -- "-$(<"$metadata/watchdog.pid")" 2>/dev/null || true
    fi
  ) &
  local watchdog_pid=$!
  register_active_pid "$watchdog_pid"
  register_active_group "$watchdog_pid"
  set +m

  local ready_deadline=$((SECONDS + DRIVER_READY_TIMEOUT_SECONDS))
  while [[ ! -f "$metadata/ready" && "$SECONDS" -lt "$ready_deadline" ]]; do
    sleep 0.05
  done
  if [[ ! -f "$metadata/ready" ]]; then
    echo "FAIL $name did not reach pre-watchdog interruption point" >&2
    cat "$case_dir/error.txt" >&2
    ((FAIL++)) || true
    if [[ -s "$metadata/race.pid" ]]; then
      register_active_group "$(<"$metadata/race.pid")"
    fi
    if [[ -s "$metadata/leader.pid" ]]; then
      register_active_group "$(<"$metadata/leader.pid")"
    fi
    cleanup_active_processes
    return
  fi

  local race_pid leader_pid descendant_pid target_tmp
  race_pid="$(<"$metadata/race.pid")"
  leader_pid="$(<"$metadata/leader.pid")"
  descendant_pid="$(<"$metadata/descendant.pid")"
  target_tmp="$(<"$metadata/temp-tree")"
  register_active_group "$race_pid"
  register_active_group "$leader_pid"

  kill -"$signal" "$suite_pid"
  sleep 0.02
  kill -"$signal" "$suite_pid" 2>/dev/null || true

  local status=0
  wait "$suite_pid" || status=$?
  unregister_active_pid "$suite_pid"
  unregister_inactive_groups
  if [[ "$status" -ne "$expected_status" ]]; then
    cat "$metadata/cleanup-trace" 2>/dev/null || true
    cat "$case_dir/error.txt" 2>/dev/null || true
  fi

  local target_watchdog_pid=""
  if [[ -s "$metadata/watchdog.pid" ]]; then
    target_watchdog_pid="$(<"$metadata/watchdog.pid")"
    register_active_group "$target_watchdog_pid"
  fi

  kill -TERM -- "-$watchdog_pid" 2>/dev/null || true
  wait "$watchdog_pid" 2>/dev/null || true
  unregister_active_pid "$watchdog_pid"
  unregister_inactive_groups

  assert_exit_eq "$status" "$expected_status" "$name (exit status)"
  assert_process_gone "$suite_pid" "$name (suite)"
  assert_process_gone "-$suite_pid" "$name (suite group)"
  assert_process_gone "$race_pid" "$name (race)"
  assert_process_gone "-$race_pid" "$name (race group)"
  assert_process_gone "$leader_pid" "$name (leader)"
  assert_process_gone "$descendant_pid" "$name (descendant)"
  assert_process_gone "-$leader_pid" "$name (leader group)"
  assert_process_gone "$watchdog_pid" "$name (external watchdog)"
  assert_process_gone "-$watchdog_pid" "$name (external watchdog group)"
  if [[ -n "$target_watchdog_pid" ]]; then
    assert_process_gone "$target_watchdog_pid" "$name (target watchdog)"
    assert_process_gone "-$target_watchdog_pid" "$name (target watchdog group)"
  fi
  unregister_inactive_groups
  if [[ -e "$target_tmp" ]]; then
    echo "FAIL $name temporary tree remains: $target_tmp" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

if [[ "${1:-}" == "self-interruption-target" ]]; then
  run_interruption_case TERM 143
  exit 1
fi

test_full_lanes() {
  local fake_go_dir="$TMP/full-lanes-go"
  local calls="$TMP/full-lanes-calls"
  local race_flags="test $RACE_FLAGS -count=1 -p 2 -parallel 2 -test.timeout=1800s"
  local lane status
  make_fake_go "$fake_go_dir"
  PATH="$fake_go_dir:$PATH" GO_TEST_ARGS_FILE="$calls" "$RACE_TEST" full >/dev/null
  for lane in graph store other remaining; do
    PATH="$fake_go_dir:$PATH" GO_LIST_MODE=full-lanes GO_TEST_ARGS_FILE="$calls" \
      "$RACE_TEST" full-lane "$lane" >/dev/null
  done
  for lane in store-{1..4} app-{1..3}; do
    PATH="$fake_go_dir:$PATH" GO_TEST_ARGS_FILE="$calls" GO_TEST_LIST_ARGS_FILE="$calls.list" \
      "$RACE_TEST" full-lane "$lane" >/dev/null
  done
  sort -u "$calls.list" | diff -u - <(
    for lane in app store; do
      printf '%s\n' "test $RACE_FLAGS -count=1 -list ^(Test|Fuzz|Example) ./internal/$lane"
    done
  )
  diff -u - "$calls" <<EOF
$race_flags ./...
$race_flags ./internal/graph
$race_flags ./internal/store
$race_flags github.com/beamfall/core/internal/app github.com/beamfall/core/internal/web
$race_flags github.com/beamfall/core/internal/web
$race_flags -run ^(ExampleStore|TestCharlie)$ ./internal/store
$race_flags -run ^(FuzzCodec|TestDelta)$ ./internal/store
$race_flags -run ^(TestAlpha|TestEcho)$ ./internal/store
$race_flags -run ^(TestBravo)$ ./internal/store
$race_flags -run ^(ExampleStore|TestBravo|TestEcho)$ ./internal/app
$race_flags -run ^(FuzzCodec|TestCharlie)$ ./internal/app
$race_flags -run ^(TestAlpha|TestDelta)$ ./internal/app
EOF
  status=0
  PATH="$fake_go_dir:$PATH" GO_LIST_MODE=empty "$RACE_TEST" full-lane other >/dev/null 2>&1 || status=$?
  assert_exit_eq "$status" 1 "empty full race lane"
  status=0
  PATH="$fake_go_dir:$PATH" GO_LIST_MODE=empty "$RACE_TEST" full-lane store-1 >/dev/null 2>&1 || status=$?
  assert_exit_eq "$status" 1 "empty store race shard"
  status=0
  PATH="$fake_go_dir:$PATH" GO_LIST_MODE=empty "$RACE_TEST" full-lane app-1 >/dev/null 2>&1 || status=$?
  assert_exit_eq "$status" 1 "empty app race shard"
  status=0
  PATH="$fake_go_dir:$PATH" GO_LIST_MODE=fail "$RACE_TEST" full-lane other >/dev/null 2>&1 || status=$?
  assert_exit_eq "$status" 17 "full race discovery failure"
  status=0
  PATH="$fake_go_dir:$PATH" "$RACE_TEST" full-lane unknown >/dev/null 2>&1 || status=$?
  assert_exit_eq "$status" 2 "unknown full race lane"
}

test_full_lanes
if [[ "${1:-}" == "full-lanes" ]]; then
  exit 0
fi

run_case pass 0 pass
run_case fail 1 fail
run_promoted_phase_case phase-green 0 0 0 0 0
run_promoted_phase_case ordinary-fail-precedence 11 0 0 0 11
run_promoted_phase_case promoted-fail-precedence 0 12 0 0 12
run_promoted_phase_case focused-fail-precedence 0 0 13 0 13
run_promoted_phase_case parser-fail-precedence 0 0 0 14 14
run_promoted_phase_case mixed-fail-precedence 11 12 13 14 11
run_promoted_phase_case mixed-promoted-over-focused-parser 0 12 13 14 12
run_promoted_phase_case mixed-focused-over-parser 0 0 13 14 13
DIFF_ORDINARY="test $RACE_FLAGS -short -count=1 -p 4 -parallel 2 -test.timeout=1800s -json"
DIFF_PKG=github.com/beamfall/core/internal
run_diff_scope_case diff-web-src-only web-src diff '[]' '' ''
run_diff_scope_case diff-embed-edit embed-edit full '[]' \
  'diff changes go:embed input internal/web/app-dist/index.html' \
  "$DIFF_ORDINARY $DIFF_PKG/consumer $DIFF_PKG/other"
run_diff_scope_case diff-embed-delete embed-delete full '[]' \
  'diff changes go:embed input internal/web/app-dist/extra.txt' \
  "$DIFF_ORDINARY $DIFF_PKG/consumer $DIFF_PKG/other"
run_diff_scope_case diff-fallback-reason go-mod full '[]' \
  'diff changes race-scope input go.mod' "$DIFF_ORDINARY $DIFF_PKG/consumer $DIFF_PKG/other"
run_discovery_failure_case list-fail fail 17 0 'package discovery failed'
run_discovery_failure_case list-empty empty 1 0 'zero packages'
run_discovery_failure_case list-whitespace whitespace 1 0 'zero packages'
run_discovery_failure_case zero-runnable excluded 1 1 'zero runnable packages'
run_leader_exit_descendant_case
run_interruption_case TERM 143
run_interruption_case INT 130
run_overlap_interruption_case TERM 143
run_overlap_interruption_case INT 130
run_fixture_self_interruption_case TERM 143
run_fixture_self_interruption_case INT 130

make_diff_fake_go() {
  local target="$1" real_go="$2"
  mkdir -p "$target"
  cat > "$target/go" <<EOF
#!/usr/bin/env bash
set -euo pipefail
REAL_GO=$(printf '%q' "$real_go")
EOF
  cat >> "$target/go" <<'EOF'

if [[ "${1:-}" == "env" ]]; then
  shift
  if [[ "${1:-}" == "CC" ]]; then
    echo "${GO_STUB_CC:-sh}"
  else
    echo ""
  fi
  exit 0
fi

if [[ "${1:-}" == "list" ]]; then
  exec env GOWORK=off "$REAL_GO" "$@"
fi

if [[ "${1:-}" == "test" ]]; then
  if [[ " $* " == *" -list "* ]]; then
    if [[ -n "${GO_LIST_TESTS:-}" ]]; then
      printf '%s\n' ${GO_LIST_TESTS}
    else
      printf '%s\n' TestAlpha TestBravo
    fi
    exit 0
  fi
  if [[ -n "${GO_TEST_ARGS_FILE:-}" ]]; then
    printf '%s\n' "$*" >>"$GO_TEST_ARGS_FILE"
  fi
  python3 - "$@" <<'PY'
import json
import os
import re
import sys

args = sys.argv[1:]
run_pat = ""
i = 0
while i < len(args):
    if args[i] == "-run" and i + 1 < len(args):
        run_pat = args[i + 1]
        i += 2
        continue
    i += 1

pkgs = [a for a in args if a.startswith("github.com/") or a.startswith("example.com/")]
tests_env = os.environ.get("GO_LIST_TESTS", "")
listed = tests_env.split() if tests_env.strip() else []
for pkg in pkgs:
    if run_pat and listed:
        for t in listed:
            if re.search(run_pat, t):
                print(json.dumps({"Time": "2026-01-01T00:00:00Z", "Action": "pass", "Package": pkg, "Test": t, "Elapsed": 0.001}))
    elif listed:
        for t in listed:
            print(json.dumps({"Time": "2026-01-01T00:00:00Z", "Action": "pass", "Package": pkg, "Test": t, "Elapsed": 0.001}))
    print(json.dumps({"Time": "2026-01-01T00:00:00Z", "Action": "pass", "Package": pkg, "Elapsed": 0.001, "Cached": False}))
PY
  exit "${GO_EXIT_CODE:-0}"
fi

echo "unsupported go call: $*" >&2
exit 1
EOF
  chmod +x "$target/go"
}

run_test_only_pruning_case() {
  local name="diff-test-only-pruning"
  local real_go
  real_go="$(command -v go)"
  local case_dir="$TMP/$name"
  local repo="$case_dir/repo"
  local fake_go="$case_dir/fake-go"
  local ev1="$case_dir/evidence-testonly"
  local ev2="$case_dir/evidence-prod"
  local args1="$case_dir/args-testonly.txt"
  local args2="$case_dir/args-prod.txt"
  mkdir -p "$repo/script" "$repo/internal/foo" "$repo/internal/consumer" \
    "$repo/internal/app" "$repo/internal/unrelated" "$ev1" "$ev2"
  cp "$RACE_TEST" "$repo/script/race-test.sh"
  chmod +x "$repo/script/race-test.sh"
  cat >"$repo/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
  printf 'package foo\n\nfunc Value() int { return 1 }\n' >"$repo/internal/foo/foo.go"
  printf 'package foo\n\nimport "testing"\n\nfunc TestFoo(t *testing.T) {}\n' >"$repo/internal/foo/foo_test.go"
  printf 'package consumer\n\nimport "github.com/beamfall/core/internal/foo"\n\nfunc Use() int { return foo.Value() }\n' >"$repo/internal/consumer/consumer.go"
  printf 'package app\n\nimport "github.com/beamfall/core/internal/foo"\n\nfunc Use() int { return foo.Value() }\n' >"$repo/internal/app/app.go"
  printf 'package unrelated\n\nfunc Other() int { return 2 }\n' >"$repo/internal/unrelated/unrelated.go"
  git -C "$repo" init -qb main
  git -C "$repo" add .
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm base
  local base_sha
  base_sha="$(git -C "$repo" rev-parse HEAD)"

  printf '\nfunc TestFooExtra(t *testing.T) {}\n' >>"$repo/internal/foo/foo_test.go"
  git -C "$repo" add internal/foo/foo_test.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm test-only

  make_diff_fake_go "$fake_go" "$real_go"

  local status=0
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev1" \
    GO_TEST_ARGS_FILE="$args1" GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/out1.txt" 2>"$case_dir/err1.txt"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name test-only (exit status)"
  if ! python3 - "$ev1/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("scope") == "diff", rec
assert rec.get("changed_packages") == ["github.com/beamfall/core/internal/foo"], rec
assert rec.get("closure_packages") == ["github.com/beamfall/core/internal/foo"], rec
assert rec.get("runnable_packages") == ["github.com/beamfall/core/internal/foo"], rec
PY
    echo "FAIL $name test-only discovery mismatch" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
  if grep -qE 'internal/(consumer|app|unrelated)' "$args1"; then
    echo "FAIL $name test-only pulled reverse dependency into go test" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  local prod_base
  prod_base="$(git -C "$repo" rev-parse HEAD)"
  printf '\n// prod change\n' >>"$repo/internal/foo/foo.go"
  git -C "$repo" add internal/foo/foo.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm prod-edit
  status=0
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev2" \
    GO_TEST_ARGS_FILE="$args2" GATE_DIFF_BASE="$prod_base" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/out2.txt" 2>"$case_dir/err2.txt"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name prod-edit (exit status)"
  if ! python3 - "$ev2/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("scope") == "diff", rec
assert rec.get("changed_packages") == ["github.com/beamfall/core/internal/foo"], rec
assert rec.get("closure_packages") == [
    "github.com/beamfall/core/internal/app",
    "github.com/beamfall/core/internal/consumer",
    "github.com/beamfall/core/internal/foo",
], rec
PY
    echo "FAIL $name prod-edit did not pull reverse dependencies" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

run_corvint_slicing_case() {
  local name="corvint-slicing"
  local real_go
  real_go="$(command -v go)"
  local case_dir="$TMP/$name"
  local repo="$case_dir/repo"
  local fake_go="$case_dir/fake-go"
  local fake_corvint="$case_dir/fake-corvint"
  mkdir -p "$repo/script" "$repo/internal/graph" "$repo/internal/foo"
  cp "$RACE_TEST" "$repo/script/race-test.sh"
  chmod +x "$repo/script/race-test.sh"
  cat >"$repo/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
  printf 'package graph\n\nfunc Value() int { return 1 }\n' >"$repo/internal/graph/graph.go"
  printf 'package graph\n\nimport "testing"\n\nfunc TestGraphTargeted(t *testing.T) {}\nfunc TestGraphOther(t *testing.T) {}\n' >"$repo/internal/graph/graph_test.go"
  printf 'package foo\n\nfunc Value() int { return 2 }\n' >"$repo/internal/foo/foo.go"
  git -C "$repo" init -qb main
  git -C "$repo" add .
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm base
  local base_sha
  base_sha="$(git -C "$repo" rev-parse HEAD)"

  printf '\n// test-only touch\n' >>"$repo/internal/graph/graph_test.go"
  git -C "$repo" add internal/graph/graph_test.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm touch-graph-test

  make_diff_fake_go "$fake_go" "$real_go"
  cat >"$fake_corvint" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
manifest=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --manifest) manifest="${2:-}"; shift 2 ;;
    *) shift ;;
  esac
done
if [[ -n "${CORVINT_TEST_STDERR:-}" ]]; then
  printf '%s\n' "$CORVINT_TEST_STDERR" >&2
fi
if [[ "${CORVINT_TEST_EXIT:-0}" -ne 0 ]]; then
  exit "${CORVINT_TEST_EXIT}"
fi
if [[ -n "$manifest" && -n "${CORVINT_TEST_MANIFEST_JSON:-}" ]]; then
  printf '%s\n' "$CORVINT_TEST_MANIFEST_JSON" >"$manifest"
fi
EOF
  chmod +x "$fake_corvint"

  # 1. NARROWED with single selected -run unit slices promoted graph.
  local ev_narrow="$case_dir/ev-narrow" args_narrow="$case_dir/args-narrow.txt" status=0
  mkdir -p "$ev_narrow"
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_narrow" \
    GO_TEST_ARGS_FILE="$args_narrow" GO_LIST_TESTS="TestGraphTargeted" \
    RACE_SHORT_USE_CORVINT=1 CORVINT="$fake_corvint" \
    CORVINT_TEST_MANIFEST_JSON='{"scope":"NARROWED","incomplete":[],"units":[{"adapter":"go","flag":"-run","pattern":"^(TestGraphTargeted)$","slice":"selected","unit":"go:github.com/beamfall/core/internal/graph"}]}' \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/narrow.out" 2>"$case_dir/narrow.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name narrowed (exit status)"
  if ! python3 - "$ev_narrow/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("corvint_scope") == "NARROWED", rec
assert rec.get("sliced_packages") == ["github.com/beamfall/core/internal/graph"], rec
assert rec.get("promoted_packages") == [], rec
assert rec.get("promoted_count") == 0, rec
PY
    echo "FAIL $name narrowed discovery mismatch" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
  if ! grep -Fq -- '-run ^(TestGraphTargeted)$ -json github.com/beamfall/core/internal/graph' "$args_narrow"; then
    echo "FAIL $name narrowed missing targeted go test args" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  # 2. NARROWED with non-empty incomplete fails closed to full promoted.
  local ev_inc="$case_dir/ev-incomplete" args_inc="$case_dir/args-inc.txt"
  mkdir -p "$ev_inc"
  status=0
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_inc" \
    GO_TEST_ARGS_FILE="$args_inc" GO_LIST_TESTS="TestGraphTargeted TestGraphOther" \
    RACE_SHORT_USE_CORVINT=1 CORVINT="$fake_corvint" RACE_SHORT_PROMOTED_SHARDS=1 \
    CORVINT_TEST_MANIFEST_JSON='{"scope":"NARROWED","incomplete":["python"],"units":[{"adapter":"go","flag":"-run","pattern":"^(TestGraphTargeted)$","slice":"selected","unit":"go:github.com/beamfall/core/internal/graph"}]}' \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/inc.out" 2>"$case_dir/inc.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name incomplete (exit status)"
  if ! python3 - "$ev_inc/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("corvint_scope") == "NARROWED", rec
assert rec.get("sliced_packages") == [], rec
assert rec.get("promoted_packages") == ["github.com/beamfall/core/internal/graph"], rec
assert rec.get("promoted_count") == 1, rec
PY
    echo "FAIL $name incomplete failed to fail closed" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  # 3. Multiple units for the same package (selected + whole) fails closed.
  local ev_multi="$case_dir/ev-multi" args_multi="$case_dir/args-multi.txt"
  mkdir -p "$ev_multi"
  status=0
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_multi" \
    GO_TEST_ARGS_FILE="$args_multi" GO_LIST_TESTS="TestGraphTargeted TestGraphOther" \
    RACE_SHORT_USE_CORVINT=1 CORVINT="$fake_corvint" RACE_SHORT_PROMOTED_SHARDS=1 \
    CORVINT_TEST_MANIFEST_JSON='{"scope":"NARROWED","incomplete":[],"units":[{"adapter":"go","flag":"-run","pattern":"^(TestGraphTargeted)$","slice":"selected","unit":"go:github.com/beamfall/core/internal/graph"},{"adapter":"go","slice":"whole","unit":"go:github.com/beamfall/core/internal/graph"}]}' \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/multi.out" 2>"$case_dir/multi.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name multi-unit (exit status)"
  if ! python3 - "$ev_multi/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("sliced_packages") == [], rec
assert rec.get("promoted_packages") == ["github.com/beamfall/core/internal/graph"], rec
assert rec.get("promoted_count") == 1, rec
PY
    echo "FAIL $name multi-unit failed to fail closed" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  # 4. Non-zero corvint exit logs reason and fails closed.
  local ev_err="$case_dir/ev-err" args_err="$case_dir/args-err.txt"
  mkdir -p "$ev_err"
  status=0
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_err" \
    GO_TEST_ARGS_FILE="$args_err" GO_LIST_TESTS="TestGraphTargeted TestGraphOther" \
    RACE_SHORT_USE_CORVINT=1 CORVINT="$fake_corvint" RACE_SHORT_PROMOTED_SHARDS=1 \
    CORVINT_TEST_EXIT=3 CORVINT_TEST_STDERR="incomplete plan" \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/err.out" 2>"$case_dir/err.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name corvint-error (exit status)"
  if ! python3 - "$ev_err/race-short-discovery.json" <<'PY'; then
import json
import sys

rec = json.load(open(sys.argv[1], encoding="utf-8"))
assert rec.get("corvint_scope") == "error", rec
assert rec.get("corvint_reason") == "exit 3: incomplete plan", rec
assert rec.get("sliced_packages") == [], rec
assert rec.get("promoted_packages") == ["github.com/beamfall/core/internal/graph"], rec
assert rec.get("promoted_count") == 1, rec
PY
    echo "FAIL $name corvint-error discovery mismatch" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

run_shard_mode_and_ffmpeg_case() {
  local name="shard-mode-and-ffmpeg"
  local real_go
  real_go="$(command -v go)"
  local case_dir="$TMP/$name"
  local repo="$case_dir/repo"
  local fake_go="$case_dir/fake-go"
  local ctrl_bin="$case_dir/ctrl-bin"
  mkdir -p "$repo/script" "$repo/internal/foo" "$repo/internal/graph" "$ctrl_bin"
  cp "$RACE_TEST" "$repo/script/race-test.sh"
  chmod +x "$repo/script/race-test.sh"
  cat >"$repo/go.mod" <<'EOF'
module github.com/beamfall/core

go 1.26
EOF
  printf 'package foo\n\nfunc Value() int { return 1 }\n' >"$repo/internal/foo/foo.go"
  printf 'package graph\n\nfunc Value() int { return 2 }\n' >"$repo/internal/graph/graph.go"
  printf 'package graph\n\nimport "testing"\n\nfunc TestA(t *testing.T) {}\n' >"$repo/internal/graph/graph_test.go"
  git -C "$repo" init -qb main
  git -C "$repo" add .
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm base
  local base_sha
  base_sha="$(git -C "$repo" rev-parse HEAD)"

  printf '\n// edit foo\n' >>"$repo/internal/foo/foo.go"
  printf '\n// edit graph\n' >>"$repo/internal/graph/graph.go"
  git -C "$repo" add internal/foo/foo.go internal/graph/graph.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm edit-both

  make_diff_fake_go "$fake_go" "$real_go"

  # On a 12-core Mac, six promoted shards would compete for four build slots.
  local budget="$case_dir/.config/build-budget/bin" platform jobs expected
  mkdir -p "$budget"
  ln -s "$fake_go/go" "$budget/go"
  printf '#!/bin/sh\necho "$TEST_PLATFORM"\n' >"$budget/uname"
  printf '#!/bin/sh\necho 12\n' >"$budget/getconf"
  chmod +x "$budget/uname" "$budget/getconf"
  while read -r platform expected jobs; do
    if (cd "$repo" && PATH="$budget:$PATH" TEST_PLATFORM="$platform" GO_STUB_CC=sh \
      GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD EXPLAIN=1 RACE_SHORT_PROMOTED_JOBS="$jobs" \
      bash script/race-test.sh short >"$case_dir/jobs.out") &&
      grep -Fq "per package, $expected at a time;" "$case_dir/jobs.out"; then
      ((PASS++)) || true
    else
      echo "FAIL $name $platform promoted jobs: expected $expected with override '$jobs'" >&2
      ((FAIL++)) || true
    fi
  done <<'CASES'
Darwin 2
Darwin 3 3
Linux 6
CASES

  # base mode skips promoted graph
  local ev_base="$case_dir/ev-base" args_base="$case_dir/args-base.txt" status=0
  mkdir -p "$ev_base"
  if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_base" \
    GO_TEST_ARGS_FILE="$args_base" GO_LIST_TESTS="TestF TestB TestE TestA TestD TestC" \
    RACE_SHORT_SHARD_MODE=base \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/base.out" 2>"$case_dir/base.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name base (exit status)"
  if ! grep -Fq 'github.com/beamfall/core/internal/foo' "$args_base" || grep -Fq 'github.com/beamfall/core/internal/graph' "$args_base"; then
    echo "FAIL $name base mode executed wrong packages" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  # promoted mode shards 0..3 partition sorted tests cleanly without ordinary foo
  local shard_args_dir="$case_dir/shard-args"
  mkdir -p "$shard_args_dir"
  local idx
  for idx in 0 1 2 3; do
    local ev_s="$case_dir/ev-s$idx"
    mkdir -p "$ev_s"
    status=0
    if (cd "$repo" && PATH="$fake_go:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_s" \
      GO_TEST_ARGS_FILE="$shard_args_dir/shard-$idx.txt" \
      GO_LIST_TESTS="TestF TestB TestE TestA TestD TestC" \
      RACE_SHORT_SHARD_MODE=promoted RACE_SHORT_PROMOTED_SHARDS=4 \
      RACE_SHORT_PROMOTED_SHARD_INDEX="$idx" RACE_SHORT_PROMOTED_JOBS=1 \
      GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
      bash "$repo/script/race-test.sh" short >"$case_dir/s$idx.out" 2>"$case_dir/s$idx.err"); then
      status=0
    else
      status=$?
    fi
    assert_exit_eq "$status" 0 "$name shard $idx (exit status)"
  done
  if ! python3 - "$shard_args_dir" <<'PY'; then
import os
import re
import sys

args_dir = sys.argv[1]
seen = []
for idx in range(4):
    path = os.path.join(args_dir, f"shard-{idx}.txt")
    content = open(path, encoding="utf-8").read()
    assert "internal/foo" not in content, f"shard {idx} ran ordinary package: {content}"
    m = re.search(r"-run \^\(([^)]+)\)\$", content)
    assert m, f"shard {idx} missing -run selector: {content}"
    seen.extend(m.group(1).split("|"))
assert len(seen) == 6, f"expected 6 test runs across shards, got {seen}"
assert sorted(seen) == ["TestA", "TestB", "TestC", "TestD", "TestE", "TestF"], seen
PY
    echo "FAIL $name promoted shards partition mismatch" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi

  # Controlled PATH without ffmpeg/ffprobe for conditional apt install check
  python3 - "$ctrl_bin" <<'PY'
import os
import sys

ctrl = sys.argv[1]
skip = {"ffmpeg", "ffprobe", "sudo", "go"}
for d in ("/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"):
    if not os.path.isdir(d):
        continue
    for entry in os.scandir(d):
        name = entry.name
        if name in skip or os.path.lexists(os.path.join(ctrl, name)):
            continue
        try:
            os.symlink(entry.path, os.path.join(ctrl, name))
        except OSError:
            pass
PY
  cat >"$ctrl_bin/sudo" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$SUDO_LOG"
EOF
  chmod +x "$ctrl_bin/sudo"

  local ev_no_ff="$case_dir/ev-no-ffmpeg" sudo_skip="$case_dir/sudo-skip.log"
  mkdir -p "$ev_no_ff"
  : >"$sudo_skip"
  status=0
  if (cd "$repo" && PATH="$fake_go:$ctrl_bin" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_no_ff" \
    SUDO_LOG="$sudo_skip" RACE_SHORT_INSTALL_FFMPEG=1 RACE_SHORT_SHARD_MODE=base \
    GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/noff.out" 2>"$case_dir/noff.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name ffmpeg-skip (exit status)"
  assert_file_eq "$sudo_skip" "" "$name ffmpeg-skip sudo log"

  # Transitive local dependency containing "ffprobe" triggers apt-get install
  mkdir -p "$repo/internal/helper"
  printf 'package helper\n\nconst Tool = "ffprobe"\n' >"$repo/internal/helper/helper.go"
  git -C "$repo" add internal/helper/helper.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm add-helper
  local helper_base
  helper_base="$(git -C "$repo" rev-parse HEAD)"

  cat >"$repo/internal/foo/foo.go" <<'EOF'
package foo

import "github.com/beamfall/core/internal/helper"

func Value() string { return helper.Tool }
EOF
  git -C "$repo" add internal/foo/foo.go
  git -C "$repo" -c user.name=t -c user.email=t@e.com commit -qm import-helper

  local ev_ff="$case_dir/ev-ffmpeg" sudo_inst="$case_dir/sudo-install.log"
  mkdir -p "$ev_ff"
  : >"$sudo_inst"
  status=0
  if (cd "$repo" && PATH="$fake_go:$ctrl_bin" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$ev_ff" \
    SUDO_LOG="$sudo_inst" RACE_SHORT_INSTALL_FFMPEG=1 RACE_SHORT_SHARD_MODE=all \
    GATE_DIFF_BASE="$helper_base" GATE_DIFF_HEAD=HEAD \
    bash "$repo/script/race-test.sh" short >"$case_dir/ff.out" 2>"$case_dir/ff.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 0 "$name ffmpeg-install (exit status)"
  if ! grep -Fq 'apt-get install -y --no-install-recommends ffmpeg' "$sudo_inst"; then
    echo "FAIL $name transitive ffprobe dep did not trigger apt-get install" >&2
    ((FAIL++)) || true
  else
    ((PASS++)) || true
  fi
}

run_shard_mode_validation_case() {
  local name="shard-mode-validation"
  local case_dir="$TMP/$name" fake_go_dir="$TMP/fake-go-$name"
  mkdir -p "$case_dir/evidence"
  make_fake_go "$fake_go_dir"

  local status=0
  if (unset RACE_SHORT_PROMOTED_SHARD_INDEX; PATH="$fake_go_dir:$PATH" GO_STUB_CC=sh \
    AGENT_EVIDENCE_DIR="$case_dir/evidence" RACE_SHORT_SHARD_MODE=bogus \
    bash "$RACE_TEST" short >/dev/null 2>"$case_dir/bogus.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 2 "$name bogus-mode"

  status=0
  if (unset RACE_SHORT_PROMOTED_SHARD_INDEX; PATH="$fake_go_dir:$PATH" GO_STUB_CC=sh \
    AGENT_EVIDENCE_DIR="$case_dir/evidence" RACE_SHORT_SHARD_MODE=promoted \
    bash "$RACE_TEST" short >/dev/null 2>"$case_dir/missing.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 2 "$name missing-index"

  status=0
  if (PATH="$fake_go_dir:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$case_dir/evidence" \
    RACE_SHORT_SHARD_MODE=promoted RACE_SHORT_PROMOTED_SHARDS=4 RACE_SHORT_PROMOTED_SHARD_INDEX=4 \
    bash "$RACE_TEST" short >/dev/null 2>"$case_dir/oob.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 2 "$name out-of-range-index"

  status=0
  if (PATH="$fake_go_dir:$PATH" GO_STUB_CC=sh AGENT_EVIDENCE_DIR="$case_dir/evidence" \
    RACE_SHORT_SHARD_MODE=base RACE_SHORT_PROMOTED_SHARD_INDEX=0 \
    bash "$RACE_TEST" short >/dev/null 2>"$case_dir/base-with-idx.err"); then
    status=0
  else
    status=$?
  fi
  assert_exit_eq "$status" 2 "$name index-under-base"
}

run_test_only_pruning_case
run_corvint_slicing_case
run_shard_mode_and_ffmpeg_case
run_shard_mode_validation_case

echo ""
if [[ "$FAIL" -gt 0 ]]; then
  echo "race-test short JSONL fixture tests: $PASS passed, $FAIL failed" >&2
  exit 1
fi
echo "race-test short JSONL fixture tests: $PASS passed, 0 failed"
