#!/usr/bin/env bash
# Selftest for the coverage and race lanes (CORE-0980): a large host overlaps
# them, every other host keeps the serial order, and a failure in either lane
# fails the gate with both results reported. The gate's own functions and its
# own tail, from the coverage step to race-short, run here against stub `go`
# and `make` commands.
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
if [ "${GATE_GO_LANES_TEST_SUPERVISED:-0}" != 1 ]; then
  exec python3 "$ROOT/script/test-process-supervisor.py" \
    GATE_GO_LANES_TEST_SUPERVISED "$0" "$@"
fi
set -euo pipefail
export GATE_PROCESS_GROUP_OWNED=0
unset GATE_DIFF_BASE GATE_DIFF_HEAD GATE_BASE_SHA GATE_HEAD_SHA GATE_MODE GATE_PREFLIGHT \
  GITHUB_WORKFLOW RELAY_VECTORS_PATH GOWORK GATE_STEP_REUSE_DIR GATE_STEP_REUSE_MAX_AGE_S \
  GATE_INFRASTRUCTURE_ABORT_FILE

TMP="$(mktemp -d "${TMPDIR:-/tmp}/gate-go-lanes.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
fail() {
  echo "gate_go_lanes_test FAIL: $*" >&2
  [ ! -f "$TMP/out" ] || sed 's/^/  out: /' "$TMP/out" >&2
  [ ! -f "$TMP/events" ] || sed 's/^/  event: /' "$TMP/events" >&2
  exit 1
}

# GATE_GO_LANES_TEST_GATE lets the same test run against another revision of the gate.
python3 - "${GATE_GO_LANES_TEST_GATE:-$ROOT/tools/gate/gate.sh}" "$TMP/lanes.sh" <<'PY'
from pathlib import Path
import sys

gate = Path(sys.argv[1]).read_text()
functions = gate[gate.index("gate_signal_group() {"):gate.index("\nchanged_paths() {")]
scope = gate.index("configure_race_short_scope() {")
functions += "\n" + gate[scope:gate.index("\n}\n", scope) + 3]
start = gate.index("\n", gate.index("\nrun_scoped_step \"ADR-0122 cross-repo wire conformance\"") + 1) + 1
end = gate.index("# ADR-0121 §5 (TEST-CORE-4)", start)
Path(sys.argv[2]).write_text(
    "#!/usr/bin/env bash\nset -euo pipefail\n" + functions + r'''
run_docker_step() { :; }
case "$HOST_CAPACITY" in
  real) gate_host_memory_snapshot() { return 1; } ;;
  fail) gate_host_capacity() { return 1; } ;;
  *) gate_host_capacity() { printf '%s\n' "$HOST_CAPACITY"; } ;;
esac
''' + gate[start:end] + '\necho "gate: green"\n'
)
PY

mkdir -p "$TMP/bin" "$TMP/repo/script"
# One stub serves `go` and `make`: it names the step and logs its start and end.
# It can wait for the other lane to start (proof of overlap), hang, or fail.
cat >"$TMP/bin/go" <<'SH'
#!/usr/bin/env bash
case "$*" in
  "run ./cmd/covratchet"*) step=coverage ;;
  race-prove|race-short) step="$1" ;;
  *TranscodeLatencyBudgets*) step=latency ;;
  *beamfall_dev_live*) step=livetv ;;
  *GOWORK*) exit 0 ;;
  env*|version*) echo stub; exit 0 ;;
  *) echo "unexpected stub command: $0 $*" >&2; exit 99 ;;
esac
echo "start $step" >>"$EVENTS"
echo "base $step ${GATE_DIFF_BASE:-none}" >>"$EVENTS"
peer=""
case "${BARRIER:-}:$step" in 1:coverage) peer=race-short ;; 1:race-short) peer=coverage ;; esac
if [ -n "$peer" ]; then
  tries=400
  until grep -qx "start $peer" "$EVENTS"; do
    tries=$((tries - 1))
    [ "$tries" -gt 0 ] || { echo "ERROR $step never overlapped $peer" >&2; exit 98; }
    sleep 0.05
  done
fi
if [ "${HANG:-}" = 1 ]; then
  echo "$$" >>"$EVENTS.pids"
  exec sleep 300
fi
echo "end $step" >>"$EVENTS"
case " ${FAIL_STEPS:-} " in *" $step "*) echo "FAIL stub $step"; exit 1 ;; esac
case " ${ABORT_STEPS:-} " in *" $step "*) exit 75 ;; esac
SH
command cp -f "$TMP/bin/go" "$TMP/bin/make"
chmod +x "$TMP/bin/go" "$TMP/bin/make" "$TMP/lanes.sh"

REPO="$TMP/repo"
command cp -f "$ROOT/script/race-test.sh" "$REPO/script/race-test.sh"
printf '.agent-evidence/\n' >"$REPO/.gitignore"
git -C "$REPO" init -q -b main
git -C "$REPO" config user.email gate@example.invalid
git -C "$REPO" config user.name gate
commit_file() { # commit_file <path>
  mkdir -p "$REPO/$(dirname "$1")"
  echo "$1" >>"$REPO/$1"
  git -C "$REPO" add -A
  git -C "$REPO" commit -q -m "$1"
}
commit_file base.txt
MAIN="$(git -C "$REPO" rev-parse HEAD)"
git -C "$REPO" checkout -q -b lane
commit_file internal/backup/one.go

GIB=$((1024 * 1024))
BIG="32 $((28 * GIB))"
SMALL="12 $((60 * GIB))"
export EVENTS="$TMP/events"
export GATE_PROCESS_SUPERVISOR="$ROOT/script/test-process-supervisor.py"
lanes() { # lanes <capacity>: run the gate tail; sets RC, writes out and events
  : >"$EVENTS"
  rm -rf "$REPO/.agent-evidence"
  RC=0
  (cd "$REPO" && HOST_CAPACITY="$1" GATE_STEP_REUSE="${REUSE:-0}" PATH="$TMP/bin:$PATH" \
    "$TMP/lanes.sh") >"$TMP/out" 2>&1 || RC=$?
}
metric() { # metric <step> <status>: the evidence holds exactly one such row
  [ "$(grep -F "\"step\":\"$1\"" "$REPO/.agent-evidence/gate-runs.jsonl" | grep -c "\"status\":\"$2\"")" -eq 1 ]
}
order() { grep -E '^(start|end) ' "$EVENTS" | tr '\n' ','; }
SERIAL="start coverage,end coverage,start latency,end latency,start livetv,end livetv,start race-prove,end race-prove,start race-short,end race-short,"
expect_serial() { # expect_serial <what>
  [ "$RC" -eq 0 ] || fail "$1: exit $RC"
  [ "$(order)" = "$SERIAL" ] || fail "$1 did not keep the serial order"
  [ "$(grep -c '^GO LANES serial: ' "$TMP/out")" -eq 1 ] || fail "$1 did not say why it is serial"
}
expect_overlap() { # expect_overlap <what>
  [ "$RC" -eq 0 ] || fail "$1: exit $RC"
  grep -q '^GO LANES overlap: ' "$TMP/out" || fail "$1 did not overlap"
}

# A large host overlaps the lanes: each stub waits for the other to start.
BARRIER=1 lanes "$BIG"
expect_overlap "large host"
grep -q '^GO LANES overlap: .*32 CPUs, 28672 MiB' "$TMP/out" || fail "overlap was not explained"
grep -qx 'GO LANES results: coverage passed; race-prove passed; race-short passed' "$TMP/out" \
  || fail "overlap did not report both results"
grep -qx 'gate: green' "$TMP/out" || fail "overlapped gate did not finish"
[ "$(grep -c '^start ' "$EVENTS")" -eq 5 ] || fail "a step was dropped or repeated"
for step in "go test + line-coverage ratchet" race-prove race-short "playback transcode latency budgets"; do
  metric "$step" pass || fail "no single pass row for $step"
done
grep -qx "base race-short $MAIN" "$EVENTS" || fail "race-short lost its diff scope"
grep -qx "base coverage none" "$EVENTS" || fail "coverage saw race-short's diff scope"
python3 - "$EVENTS" <<'PY' || fail "overlapped order is wrong"
import sys

at = open(sys.argv[1]).read().splitlines().index
assert at("end race-prove") < at("start race-short")
# The latency budgets run with nothing alongside.
assert at("start latency") > max(at("end coverage"), at("end race-short"))
assert at("end latency") < at("start livetv")
PY

# Every other host keeps the serial order.
lanes "$SMALL"; expect_serial "12-core host"
lanes "23 $((60 * GIB))"; expect_serial "host one CPU short"
lanes "64 $((20 * GIB - 1))"; expect_serial "host short of memory"
lanes "24 $((20 * GIB))"; expect_overlap "host at both thresholds"
for unknown in fail real " " "32" "32 lots" "many $((60 * GIB))" "-1 -1"; do
  lanes "$unknown"; expect_serial "unreadable capacity '$unknown'"
  grep -q 'could not be read' "$TMP/out" || fail "detection failure '$unknown' was not named"
done

# The real probe prints two whole numbers. Linux without cgroup v2 is unknown.
awk '/^gate_host_(memory_snapshot|capacity)\(\)/,/^}/' "$TMP/lanes.sh" >"$TMP/probe.sh"
if probe="$(bash -c '. "$1"; gate_host_capacity' _ "$TMP/probe.sh" 2>/dev/null)"; then
  [[ "$probe" =~ ^[1-9][0-9]*\ [0-9]+$ ]] || fail "host capacity probe printed '$probe'"
elif [ "$(uname -s)" != Linux ] || [ -f /sys/fs/cgroup/cgroup.controllers ]; then
  fail "host capacity probe failed"
fi

# race-short could run a heavy package's full suite: stay serial.
commit_file internal/app/one.go
lanes "$BIG"; expect_serial "changed heavy package"
grep -q 'full suite of a changed heavy package' "$TMP/out" || fail "heavy package was not named"
git -C "$REPO" reset -q --hard HEAD~1
commit_file internal/app/sub/one.go
lanes "$BIG"; expect_overlap "subpackage of a heavy package"
git -C "$REPO" reset -q --hard HEAD~1

# A failure in either lane fails the gate, after the other lane has finished.
FAIL_STEPS=coverage BARRIER=1 lanes "$BIG"
[ "$RC" -eq 1 ] || fail "coverage failure: exit $RC"
grep -qx 'GO LANES results: coverage failed; race-prove passed; race-short passed' "$TMP/out" \
  || fail "coverage failure hid a result"
metric "go test + line-coverage ratchet" fail || fail "no fail row for coverage"
metric race-short pass || fail "no pass row for race-short"
! grep -q '^start latency' "$EVENTS" || fail "gate went on after coverage failed"

FAIL_STEPS=race-short BARRIER=1 lanes "$BIG"
[ "$RC" -eq 1 ] || fail "race-short failure: exit $RC"
grep -qx 'GO LANES results: coverage passed; race-prove passed; race-short failed' "$TMP/out" \
  || fail "race-short failure hid a result"
metric race-short fail || fail "no fail row for race-short"
metric "go test + line-coverage ratchet" pass || fail "no pass row for coverage"
! grep -q '^start latency' "$EVENTS" || fail "gate went on after race-short failed"

FAIL_STEPS=race-prove lanes "$BIG"
[ "$RC" -eq 1 ] || fail "race-prove failure: exit $RC"
grep -qx 'GO LANES results: coverage passed; race-prove failed; race-short not run (race-prove failed)' "$TMP/out" \
  || fail "race-prove failure hid a result"
! grep -q '^start race-short' "$EVENTS" || fail "race-short ran without a live detector"
! grep -q '^start latency' "$EVENTS" || fail "gate went on after race-prove failed"

# An aborted lane stays an abort (75) unless the other lane really failed.
ABORT_STEPS=coverage lanes "$BIG"
[ "$RC" -eq 75 ] || fail "aborted lane: exit $RC, want 75"
ABORT_STEPS=coverage FAIL_STEPS=race-short lanes "$BIG"
[ "$RC" -eq 1 ] || fail "abort hid a failure: exit $RC"

# A serial failure still stops the gate at once.
FAIL_STEPS=coverage lanes "$SMALL"
[ "$RC" -eq 1 ] || fail "serial coverage failure: exit $RC"
[ "$(order)" = "start coverage,end coverage," ] || fail "serial gate went on after a failure"

# Both layouts write the same reuse records, so either can reuse the other's.
reused() { grep -cE '^REUSE (go test \+ line-coverage ratchet|race-prove|race-short)( |$)' "$TMP/out" || true; }
for layouts in "$SMALL|$BIG" "$BIG|$SMALL"; do
  rm -rf "$REPO/.git/gate-step-reuse"
  REUSE=1 lanes "${layouts%|*}"
  [ "$RC" -eq 0 ] && [ "$(reused)" -eq 0 ] || fail "first run with reuse on: exit $RC"
  REUSE=1 lanes "${layouts#*|}"
  [ "$RC" -eq 0 ] && [ "$(reused)" -eq 3 ] || fail "layouts do not share reuse records: exit $RC"
done

# Interruption retires both lanes.
rm -f "$EVENTS.pids"
: >"$EVENTS"
(cd "$REPO" && HANG=1 HOST_CAPACITY="$BIG" GATE_STEP_REUSE=0 PATH="$TMP/bin:$PATH" \
  exec "$TMP/lanes.sh") >"$TMP/out" 2>&1 &
gate_pid=$!
tries=400
# coverage and race-prove are the first pair of lanes.
until [ -f "$EVENTS.pids" ] && [ "$(wc -l <"$EVENTS.pids")" -ge 2 ]; do
  tries=$((tries - 1))
  [ "$tries" -gt 0 ] || fail "both lanes did not start"
  sleep 0.05
done
kill -TERM "$gate_pid"
RC=0
wait "$gate_pid" || RC=$?
[ "$RC" -eq 143 ] || fail "interrupted gate: exit $RC, want 143"
while read -r pid; do
  ! kill -0 "$pid" 2>/dev/null || fail "interruption left lane process $pid running"
done <"$EVENTS.pids"

echo "gate_go_lanes_test: ok"
