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
# It can wait for the other lane to start (proof of overlap), hang, fail, or have
# its whole process group signalled from outside the gate.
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
case " ${HANG_STEPS:-} " in *" $step "*)
  echo "$$" >>"$EVENTS.pids"
  exec sleep 300 ;;
esac
case " ${ABORT_STEPS:-} " in *" $step "*)
  echo "output before the signal"
  kill -"${ABORT_SIGNAL:-TERM}" -- "-$(ps -o pgid= -p $$ | tr -d ' ')"
  sleep 60 ;;
esac
# One step ends while its evidence row cannot be written. Its peer repairs the
# file once the gate has said so, so nothing later trips over it.
case "${UNRECORDED:-}:$step" in
  coverage:coverage) . "$EVIDENCE_BREAK" ;;
  coverage:race-short) . "$EVIDENCE_REPAIR" ;;
esac
echo "end $step" >>"$EVENTS"
case " ${FAIL_STEPS:-} " in *" $step "*) echo "FAIL stub $step"; exit 1 ;; esac
case " ${EXIT75_STEPS:-} " in *" $step "*) exit 75 ;; esac
SH
command cp -f "$TMP/bin/go" "$TMP/bin/make"
chmod +x "$TMP/bin/go" "$TMP/bin/make" "$TMP/lanes.sh"

# The preflight that runs this test exports its own evidence directory.
unset AGENT_EVIDENCE_DIR
export GATE_OUT="$TMP/out" EVIDENCE_BREAK="$TMP/break.sh" EVIDENCE_REPAIR="$TMP/repair.sh"
cat >"$EVIDENCE_BREAK" <<'SH'
mv .agent-evidence/gate-runs.jsonl .agent-evidence/kept
mkdir .agent-evidence/gate-runs.jsonl
SH
cat >"$EVIDENCE_REPAIR" <<'SH'
tries=400
until grep -q '^ERROR: release evidence row could not be written' "$GATE_OUT" || [ "$tries" -eq 0 ]; do
  tries=$((tries - 1))
  sleep 0.05
done
rmdir .agent-evidence/gate-runs.jsonl
mv .agent-evidence/kept .agent-evidence/gate-runs.jsonl
SH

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
  rm -rf "$REPO/.agent-evidence" "$TMP/receipt"
  RC=0
  (cd "$REPO" && HOST_CAPACITY="$1" GATE_STEP_REUSE="${REUSE:-0}" \
    GATE_INFRASTRUCTURE_ABORT_FILE="$TMP/receipt" PATH="${SHIM:+$SHIM:}$TMP/bin:$PATH" \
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

# GNU cat 9 can copy with copy_file_range, which does not lock the shared offset
# of a regular file: two that run together overwrite each other. These stand-ins
# always leave that gap open, so output written by both lanes at once is lost.
mkdir -p "$TMP/unlocked"
cat >"$TMP/unlocked/cat" <<'PY'
#!/usr/bin/env python3
import os
import stat
import subprocess
import sys
import time

tool = os.path.basename(sys.argv[0])
data = subprocess.run([f"/usr/bin/{tool}" if tool == "tail" else "/bin/cat", *sys.argv[1:]],
                      stdout=subprocess.PIPE).stdout
if stat.S_ISREG(os.fstat(1).st_mode):
    at = os.lseek(1, 0, os.SEEK_CUR)
    time.sleep(1)
    os.pwrite(1, data, at)
    os.lseek(1, at + len(data), os.SEEK_SET)
else:
    sys.stdout.buffer.write(data)
PY
chmod +x "$TMP/unlocked/cat"
command cp -f "$TMP/unlocked/cat" "$TMP/unlocked/tail"
whole_output() { # whole_output <verdict> <step>...: each lane's lines appear once
  local verdict="$1" step
  shift
  for step in "$@"; do
    [ "$(grep -cxF "RUN $step" "$TMP/out")" -eq 1 ] && [ "$(grep -c "^$verdict $step elapsed_s=" "$TMP/out")" -eq 1 ] \
      || fail "lanes that ended together lost output of $step"
  done
}
SHIM="$TMP/unlocked" BARRIER=1 lanes "$BIG"
expect_overlap "lanes ending together"
whole_output PASS "go test + line-coverage ratchet" race-prove race-short
SHIM="$TMP/unlocked" BARRIER=1 FAIL_STEPS="coverage race-short" lanes "$BIG"
[ "$RC" -eq 1 ] || fail "both lanes failed: exit $RC"
whole_output FAIL "go test + line-coverage ratchet" race-short
for step in coverage race-short; do
  [ "$(grep -cx "FAIL stub $step" "$TMP/out")" -eq 1 ] || fail "failure output of $step was lost"
done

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

# The tightest cgroup v2 limit on the way up to the mount counts, and a limit
# that could go unseen makes the host unknown. The probe's own code runs here
# against a made-up cgroup tree on a 64-CPU host with 48 GiB available.
CG="$TMP/cgroup"
python3 - "$TMP/probe.sh" "$TMP/cgroup-probe.sh" "$CG" <<'PY'
from pathlib import Path
import sys

text = Path(sys.argv[1]).read_text()
text = text[text.index("gate_host_capacity() {"):]
for old, new in {
    'sys.platform == "linux"': "True",
    "len(os.sched_getaffinity(0))": "64",
    '"/sys/fs/cgroup"': repr(sys.argv[3]),
    '"/proc/self/cgroup"': repr(sys.argv[3] + ".self"),
}.items():
    assert text.count(old) == 1, f"probe no longer reads {old} once"
    text = text.replace(old, new)
Path(sys.argv[2]).write_text(
    "gate_host_memory_snapshot() { echo '0 %d 0'; }\n" % (48 * 1024 * 1024) + text)
PY
capacity() { # capacity <what> <expected; empty = unknown>
  local got
  got="$(bash -c '. "$1"; gate_host_capacity' _ "$TMP/cgroup-probe.sh" 2>/dev/null)" || got=""
  [ "$got" = "$2" ] || fail "cgroup capacity, $1: '$got', want '$2'"
}
memory_limit() { # memory_limit <cgroup dir> <max> <current> <inactive_file>
  echo "$2" >"$1/memory.max"
  echo "$3" >"$1/memory.current"
  printf 'anon 1\ninactive_file %s\n' "$4" >"$1/memory.stat"
}
mkdir -p "$CG/slice/job"
echo "0::/slice/job" >"$CG.self"
capacity "no cgroup v2" ""
echo "cpu memory" >"$CG/cgroup.controllers"
capacity "no limits" "64 $((48 * GIB))"
echo "max 100000" >"$CG/slice/job/cpu.max"
memory_limit "$CG/slice/job" max 0 0
capacity "limits set to max" "64 $((48 * GIB))"
echo "850000 100000" >"$CG/slice/job/cpu.max"
capacity "own CPU quota" "8 $((48 * GIB))"
echo "400000 100000" >"$CG/slice/cpu.max"
capacity "parent CPU quota" "4 $((48 * GIB))"
memory_limit "$CG/slice/job" $((30 * GIB * 1024)) $((12 * GIB * 1024)) $((2 * GIB * 1024))
capacity "own memory limit less what is in use" "4 $((20 * GIB))"
memory_limit "$CG/slice" $((10 * GIB * 1024)) $((11 * GIB * 1024)) 0
capacity "exhausted parent memory limit" "4 0"
echo "0::/elsewhere" >"$CG.self"
capacity "own cgroup out of sight" ""

# race-short could run a heavy package's full suite: stay serial.
commit_file internal/app/one.go
lanes "$BIG"; expect_serial "changed heavy package"
grep -q 'full suite of a changed heavy package' "$TMP/out" || fail "heavy package was not named"
git -C "$REPO" reset -q --hard HEAD~1
commit_file internal/app/sub/one.go
lanes "$BIG"; expect_overlap "subpackage of a heavy package"
git -C "$REPO" reset -q --hard HEAD~1

# Without a readable list of heavy packages, any change might touch one.
printf '#!/usr/bin/env bash\n' >"$REPO/script/race-test.sh"
git -C "$REPO" commit -qam "no heavy package list"
lanes "$BIG"; expect_serial "missing heavy package list"
grep -q 'full suite of a changed heavy package' "$TMP/out" || fail "missing heavy package list was not named"
git -C "$REPO" reset -q --hard HEAD~1
# Without a diff base race-short runs its full-tree scope, which promotes nothing.
git -C "$REPO" branch -q -m main trunk
lanes "$BIG"; expect_overlap "no diff base"
grep -qx "base race-short none" "$EVENTS" || fail "race-short had a diff base after all"
git -C "$REPO" branch -q -m trunk main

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

# A signal from outside the gate to a step's processes interrupts the gate (75)
# in either layout: an abort row, a receipt, the sender note and the output.
expect_abort() { # expect_abort <what> <step> <status>
  [ "$RC" -eq 75 ] || fail "$1: exit $RC, want 75"
  metric "$2" abort || fail "$1: no abort row"
  printf 'gate infrastructure aborted\nstep=%s\nstatus=%s\n' "$2" "$3" | cmp -s - "$TMP/receipt" \
    || fail "$1: wrong or missing receipt"
  grep -qx "gate infrastructure aborted: step=$2 status=$3" "$TMP/out" || fail "$1: abort was not reported"
  grep -qx "output before the signal" "$TMP/out" || fail "$1: output was lost"
  [ "$3" -ne 143 ] || grep -q '^NOTE gate step wrapper received SIGTERM at ' "$TMP/out" || fail "$1: no sender note"
  ! grep -q '^gate: green' "$TMP/out" || fail "$1: gate went green"
}
lane_results() { # lane_results <what> <coverage> <race-prove> <race-short>
  grep -qx "GO LANES results: coverage $2; race-prove $3; race-short $4" "$TMP/out" || fail "$1: wrong results line"
  ! grep -q '^start latency' "$EVENTS" || fail "$1: gate went on"
}
COVERAGE="go test + line-coverage ratchet"
ABORT_STEPS=coverage lanes "$SMALL"
expect_abort "serial coverage hit by TERM" "$COVERAGE" 143
ABORT_STEPS=coverage lanes "$BIG"
expect_abort "coverage hit by TERM" "$COVERAGE" 143
lane_results "coverage hit by TERM" aborted passed passed
metric race-short pass || fail "coverage hit by TERM: no pass row for race-short"
ABORT_STEPS=race-short lanes "$BIG"
expect_abort "race-short hit by TERM" race-short 143
lane_results "race-short hit by TERM" passed passed aborted
ABORT_SIGNAL=KILL ABORT_STEPS=coverage lanes "$BIG"
expect_abort "coverage hit by KILL" "$COVERAGE" 137
ABORT_STEPS=race-prove lanes "$BIG"
expect_abort "aborted race-prove" race-prove 143
lane_results "aborted race-prove" passed aborted "not run (race-prove aborted)"
! grep -q '^start race-short' "$EVENTS" || fail "race-short ran without a live detector"
ABORT_STEPS="coverage race-prove" lanes "$BIG"
[ "$RC" -eq 75 ] && [ -s "$TMP/receipt" ] || fail "both lanes aborted: exit $RC, want 75 and a receipt"
lane_results "both lanes aborted" aborted aborted "not run (race-prove aborted)"

# A real failure in the other lane outranks the abort, and no receipt says
# otherwise. Neither lane's outcome depends on which ended first.
expect_failure_over_abort() { # expect_failure_over_abort <what> <failed step> <aborted step>
  [ "$RC" -eq 1 ] || fail "$1: exit $RC, want 1"
  metric "$2" fail || fail "$1: no fail row"
  metric "$3" abort || fail "$1: no abort row"
  [ ! -e "$TMP/receipt" ] || fail "$1: an abort receipt contradicts the failure"
}
ABORT_STEPS=coverage FAIL_STEPS=race-short lanes "$BIG"
expect_failure_over_abort "failed race-short, aborted coverage" race-short "$COVERAGE"
lane_results "failed race-short, aborted coverage" aborted passed failed
ABORT_STEPS=race-short FAIL_STEPS=coverage lanes "$BIG"
expect_failure_over_abort "failed coverage, aborted race-short" "$COVERAGE" race-short
lane_results "failed coverage, aborted race-short" failed passed aborted
ABORT_STEPS=race-prove FAIL_STEPS=coverage lanes "$BIG"
expect_failure_over_abort "failed coverage, aborted race-prove" "$COVERAGE" race-prove
lane_results "failed coverage, aborted race-prove" failed aborted "not run (race-prove aborted)"
ABORT_STEPS=coverage FAIL_STEPS=race-prove lanes "$BIG"
expect_failure_over_abort "failed race-prove, aborted coverage" race-prove "$COVERAGE"
lane_results "failed race-prove, aborted coverage" aborted failed "not run (race-prove failed)"

# A command that merely exits 75 failed; nothing interrupted it.
EXIT75_STEPS=race-short lanes "$BIG"
[ "$RC" -eq 1 ] && metric race-short fail && [ ! -e "$TMP/receipt" ] || fail "plain exit 75 passed for an abort: exit $RC"
lane_results "plain exit 75" passed passed failed

# wait_parallel itself: order never matters, a failure nobody waited for still
# counts, and a step without a result is a failure.
python3 - "$TMP/lanes.sh" "$TMP/wait.sh" <<'PY'
from pathlib import Path
import sys

text = Path(sys.argv[1]).read_text()
Path(sys.argv[2]).write_text(text[:text.index("\nrun_docker_step() {")] + r'''
pass() { :; }
fails() { echo "FAIL stub"; return 9; }
aborted() { bash -c 'kill -TERM -- "-$(ps -o pgid= -p $$ | tr -d " ")"; sleep 60'; }
expect() { # expect <status> <start these> <wait for these>
  local want="$1" got=0 step pid pids=""
  GATE_PARALLEL_FAILED=0
  rm -f "$GATE_INFRASTRUCTURE_ABORT_FILE"
  for step in $2; do start_parallel_step "pid_$step" "$step" "$step"; done
  sleep "${SETTLE:-0}"
  for step in $3; do pid="pid_$step"; pids="$pids ${!pid}"; done
  wait_parallel $pids || got=$?
  [ "$got" -eq "$want" ] || { echo "WAIT started ($2), waited for ($3): $got, want $want"; exit 1; }
  if [ "$want" -eq 75 ]; then test -s "$GATE_INFRASTRUCTURE_ABORT_FILE"; else test ! -e "$GATE_INFRASTRUCTURE_ABORT_FILE"; fi \
    || { echo "WAIT started ($2), waited for ($3): wrong receipt"; exit 1; }
  [ -z "${GATE_PARALLEL_RUNNING// /}" ] || { echo "WAIT left steps unreported: $GATE_PARALLEL_RUNNING"; exit 1; }
}
expect 0 "pass" "pass"
expect 75 "aborted pass" "aborted pass"
expect 75 "aborted pass" "pass aborted"
expect 1 "fails aborted" "fails aborted"
expect 1 "aborted fails" "aborted fails"
SETTLE=2 expect 1 "aborted fails" "aborted"
GATE_PARALLEL_FAILED=0
for lost in 999999 ""; do
  if wait_parallel "$lost"; then echo "WAIT passed a step it never started: '$lost'"; exit 1; fi
done
start_parallel_step pid_aborted aborted aborted
got=0
wait_parallel 999999 "$pid_aborted" || got=$?
[ "$got" -eq 1 ] || { echo "WAIT an abort hid a lost step: $got"; exit 1; }
# Both forms fail a step whose verdict cannot be recorded, with errexit off too.
in_parallel() { start_parallel_step pid_only "$@"; wait_parallel "$pid_only"; }
broken() { # broken <part> <run_step or in_parallel> <command>
  case "$1" in
    row) gate_metric() { [ "$2" = running ]; } ;;
    timer) gate_elapsed_ns() { return 1; } ;;
    receipt) GATE_INFRASTRUCTURE_ABORT_FILE="$PWD/absent/receipt" ;;
  esac
  "$2" "$3" "$3"
}
for form in run_step in_parallel; do
  for case in "row pass" "timer pass" "row aborted" "timer aborted" "receipt aborted"; do
    got=0
    rm -f "$GATE_INFRASTRUCTURE_ABORT_FILE"
    (GATE_PARALLEL_FAILED=0; broken "${case% *}" "$form" "${case#* }") || got=$?
    [ "$got" -eq 1 ] && [ ! -e "$GATE_INFRASTRUCTURE_ABORT_FILE" ] \
      || { echo "WAIT $form with a broken $case: $got, want 1 and no receipt"; exit 1; }
  done
done
echo "wait_parallel: ok"
''')
PY
(cd "$REPO" && GATE_STEP_REUSE=0 GATE_INFRASTRUCTURE_ABORT_FILE="$TMP/receipt" bash "$TMP/wait.sh") >"$TMP/out" 2>&1 \
  || fail "wait_parallel lost a result"
grep -qx 'wait_parallel: ok' "$TMP/out" || fail "wait_parallel checks did not finish"

# A pass whose evidence row was refused is a failure, as it is in serial order.
GATE_MODE=release UNRECORDED=coverage BARRIER=1 lanes "$BIG"
[ "$RC" -eq 1 ] || fail "coverage without an evidence row: exit $RC, want 1"
lane_results "coverage without an evidence row" failed passed passed
metric race-short pass || fail "coverage without an evidence row: the evidence file was not repaired"

# The earlier lint, build and fuzz wave follows the same rule.
WAVE="$TMP/wave"
mkdir -p "$WAVE/bin" "$WAVE/script"
python3 - "${GATE_GO_LANES_TEST_GATE:-$ROOT/tools/gate/gate.sh}" "$TMP/lanes.sh" "$TMP/wave.sh" <<'PY'
from pathlib import Path
import sys

gate, lanes = (Path(path).read_text() for path in sys.argv[1:3])
start = gate.index("\nstart_parallel_step pid_golangci_lint ")
last = '\nwait_parallel "$pid_go_vet" "$pid_client_drm" "$pid_scenario_ledger"\n'
end = gate.index(last, start) + len(last)
Path(sys.argv[3]).write_text(
    lanes[:lanes.index("\nrun_docker_step() {")] + gate[start:end] + 'echo "wave: green"\n')
PY
cat >"$WAVE/bin/go" <<'SH'
#!/usr/bin/env bash
started() { tries=400; until [ -e "started-$1" ] || [ "$tries" -eq 0 ]; do tries=$((tries - 1)); sleep 0.05; done; }
case "${UNRECORDED:-}:${0##*/} $*" in
  # go build ends while fuzz and the capability manifest still run.
  1:go\ build*) started fuzz; started capability; . "$EVIDENCE_BREAK" ;;
  1:make\ fuzz) : >started-fuzz; started build-broken; . "$EVIDENCE_REPAIR"; : >started-repaired ;;
  1:capability*) : >started-capability; started repaired ;;
esac
case "$*" in build*) : >started-build-broken ;; esac
SH
chmod +x "$WAVE/bin/go"
for stub in bin/make script/capability-manifest-check.sh script/client-drm-eme-check.sh; do
  command cp -f "$WAVE/bin/go" "$WAVE/$stub"
done
wave() { # wave: run the early parallel steps; sets RC, writes out
  rm -rf "$WAVE/.agent-evidence" "$WAVE"/started-*
  RC=0
  (cd "$WAVE" && GATE_MODE=release GATE_STEP_REUSE=0 PATH="$WAVE/bin:$PATH" bash "$TMP/wave.sh") >"$TMP/out" 2>&1 || RC=$?
}
wave
[ "$RC" -eq 0 ] && grep -qx 'wave: green' "$TMP/out" || fail "early wave: exit $RC"
UNRECORDED=1 wave
grep -qx 'ERROR: release evidence row could not be written: go build' "$TMP/out" || fail "early wave: evidence row was not refused"
[ "$RC" -eq 1 ] && ! grep -q '^wave: green' "$TMP/out" || fail "early wave without an evidence row for go build: exit $RC, want 1"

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

# Interrupting the gate retires both lanes, whichever pair is running.
for pair in "coverage race-prove" "coverage race-short"; do
  rm -f "$EVENTS.pids"
  : >"$EVENTS"
  (cd "$REPO" && HANG_STEPS="$pair" HOST_CAPACITY="$BIG" GATE_STEP_REUSE=0 PATH="$TMP/bin:$PATH" \
    exec "$TMP/lanes.sh") >"$TMP/out" 2>&1 &
  gate_pid=$!
  tries=400
  until [ -f "$EVENTS.pids" ] && [ "$(wc -l <"$EVENTS.pids")" -ge 2 ]; do
    tries=$((tries - 1))
    [ "$tries" -gt 0 ] || fail "$pair did not both start"
    sleep 0.05
  done
  kill -TERM "$gate_pid"
  RC=0
  wait "$gate_pid" || RC=$?
  [ "$RC" -eq 143 ] || fail "gate interrupted during $pair: exit $RC, want 143"
  while read -r pid; do
    ! kill -0 "$pid" 2>/dev/null || fail "interruption left lane process $pid of $pair running"
  done <"$EVENTS.pids"
done

echo "gate_go_lanes_test: ok"
