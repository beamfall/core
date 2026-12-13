#!/usr/bin/env bash
# CORE-0980: the support-script-tests scheduler and the GATE_PARALLEL=0 knob.
# Drives the real gate.sh functions against stub tests in a scratch tree:
#   - non-machinery tests run concurrently (a rendezvous that a serial run
#     could never satisfy) and every red one is named and fails the step;
#   - the gate-machinery lane stays serial and stops at its first red;
#   - GATE_PARALLEL=0 restores the serial chain that stops at the first red,
#     and runs start_parallel_step members inline with their failure kept.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail() { echo "gate_parallel_test: FAIL: $*" >&2; exit 1; }

FUNCS="$TMP/funcs.sh"
for fn in gate_monotonic_ns gate_elapsed_ns gate_parallel_enabled gate_support_tests \
  gate_support_machinery_test gate_support_jobs gate_support_run_one \
  gate_support_parallel run_support_orchestration_tests start_parallel_step wait_parallel; do
  awk -v name="$fn" '$0 ~ "^" name "\\(\\) \\{" {on=1} on {print} on && /^\}/ {exit}' \
    "$ROOT/tools/gate/gate.sh" >>"$FUNCS"
  grep -q "^$fn() {" "$FUNCS" || fail "gate.sh lost $fn"
done

# Every suite member must exist, so a typo cannot silently drop a test.
# shellcheck source=/dev/null
source "$FUNCS"
while IFS= read -r command; do
  read -ra words <<<"$command"
  path="${words[0]}"
  [ "$path" != python3 ] || path="${words[1]}"
  [ -f "$ROOT/$path" ] || fail "support suite names a missing test: $command"
done <<<"$(gate_support_tests)"

# Stub tree. Machinery names come from gate_support_machinery_test.
WORK="$TMP/work"
mkdir -p "$WORK/tools/gate" "$WORK/script"
cd "$WORK"
cat >"$WORK/script/rendezvous_test.sh" <<'SH'
#!/usr/bin/env bash
# <self> <peer>: pass only if the peer starts while this test is running.
touch "$MARKS/$1.started"
for _ in $(seq 1 100); do
  [ -f "$MARKS/$2.started" ] && exit 0
  sleep 0.1
done
echo "peer $2 never ran beside $1"
exit 1
SH
cat >"$WORK/script/red_test.sh" <<'SH'
#!/usr/bin/env bash
echo "planted red output"
exit 3
SH
cat >"$WORK/script/green_test.sh" <<'SH'
#!/usr/bin/env bash
echo "green $1" >>"$MARKS/order"
SH
# Interruption tests (gate_latest, gate_capacity) need SIGINT and SIGQUIT at
# their defaults, which a bare `&` job would leave ignored.
cat >"$WORK/script/signal_test.sh" <<'SH'
#!/usr/bin/env bash
python3 -c 'import signal, sys
ignored = [s.name for s in (signal.SIGINT, signal.SIGQUIT) if signal.getsignal(s) is signal.SIG_IGN]
sys.exit("ignored: " + " ".join(ignored) if ignored else 0)'
SH
for name in gate_rerun_test.sh gate_step_reuse_test.sh gate_cleanup_test.sh; do
  cat >"$WORK/tools/gate/$name" <<SH
#!/usr/bin/env bash
mkdir "\$MARKS/machinery.lock" || { echo "machinery tests overlapped"; exit 1; }
"$WORK/script/signal_test.sh" || exit 1
sleep 0.3
echo "ran $name" >>"\$MARKS/machinery"
rmdir "\$MARKS/machinery.lock"
[ "\${RED_MACHINERY:-}" != "$name" ] || exit 4
SH
done
chmod +x "$WORK"/script/*.sh "$WORK"/tools/gate/*.sh

reset_marks() { export MARKS="$TMP/marks.$1"; mkdir -p "$MARKS"; }
suite() { printf '%s\n' "$@"; }

# 1. Concurrency, serial machinery, all green.
reset_marks green
out="$TMP/green.out"
GATE_SUPPORT_JOBS=2 gate_support_parallel \
  "script/rendezvous_test.sh a b" tools/gate/gate_rerun_test.sh \
  "script/rendezvous_test.sh b a" tools/gate/gate_step_reuse_test.sh \
  tools/gate/gate_cleanup_test.sh script/signal_test.sh >"$out" 2>&1 || { cat "$out" >&2; fail "green suite went red"; }
[ "$(grep -c '^PASS support test' "$out")" = 6 ] || fail "green suite did not report six passes"
[ "$(cat "$MARKS/machinery")" = "$(printf 'ran gate_rerun_test.sh\nran gate_step_reuse_test.sh\nran gate_cleanup_test.sh')" ] \
  || fail "machinery lane lost its suite order"
[ "$(grep '^=== support test:' "$out" | sed 's/^=== support test: //')" = "$(printf '%s\n' \
  "script/rendezvous_test.sh a b" tools/gate/gate_rerun_test.sh "script/rendezvous_test.sh b a" \
  tools/gate/gate_step_reuse_test.sh tools/gate/gate_cleanup_test.sh script/signal_test.sh)" ] \
  || fail "output is not printed in suite order"

# 2. A red non-machinery test is named, its output kept, the rest still run.
reset_marks red
out="$TMP/red.out"
if GATE_SUPPORT_JOBS=3 gate_support_parallel "script/green_test.sh 1" script/red_test.sh \
  "script/green_test.sh 2" tools/gate/gate_rerun_test.sh >"$out" 2>&1; then
  fail "a red support test did not fail the step"
fi
grep -q '^FAIL support test status=3 elapsed_s=[0-9]*: script/red_test.sh$' "$out" || fail "red test not named"
grep -q '^planted red output$' "$out" || fail "red test output was dropped"
[ "$(grep -c '^PASS support test' "$out")" = 3 ] || fail "a red test stopped its peers"

# 3. A red machinery test stops the machinery lane; the unrun ones are named.
reset_marks machinery
out="$TMP/machinery.out"
if RED_MACHINERY=gate_rerun_test.sh GATE_SUPPORT_JOBS=2 gate_support_parallel \
  tools/gate/gate_rerun_test.sh "script/green_test.sh 1" tools/gate/gate_step_reuse_test.sh \
  tools/gate/gate_cleanup_test.sh >"$out" 2>&1; then
  fail "a red machinery test did not fail the step"
fi
grep -q '^FAIL support test status=4 .*: tools/gate/gate_rerun_test.sh$' "$out" || fail "red machinery test not named"
grep -q '^NOT RUN support test .*: tools/gate/gate_step_reuse_test.sh$' "$out" || fail "machinery lane ran past its red"
grep -q '^NOT RUN support test .*: tools/gate/gate_cleanup_test.sh$' "$out" || fail "machinery lane ran past its red"
grep -q '^PASS support test .*: script/green_test.sh 1$' "$out" || fail "machinery red stopped the parallel tests"

# 4. GATE_SUPPORT_JOBS must be a positive integer.
for bad in 0 x -1; do
  if GATE_SUPPORT_JOBS="$bad" gate_support_parallel "script/green_test.sh 1" >/dev/null 2>&1; then
    fail "GATE_SUPPORT_JOBS=$bad was accepted"
  fi
done

# 5. GATE_PARALLEL=0: one serial chain in suite order, stopping at the first red.
reset_marks serial
# shellcheck disable=SC2329  # replaces the suite run_support_orchestration_tests reads
gate_support_tests() { suite "script/green_test.sh 1" "script/green_test.sh 2" script/red_test.sh "script/green_test.sh 3"; }
if GATE_PARALLEL=0 run_support_orchestration_tests >"$TMP/serial.out" 2>&1; then
  fail "GATE_PARALLEL=0 hid a red test"
fi
[ "$(cat "$MARKS/order")" = "$(printf 'green 1\ngreen 2')" ] || fail "GATE_PARALLEL=0 did not stop at the first red in order"
grep -q '^=== support test' "$TMP/serial.out" && fail "GATE_PARALLEL=0 ran the parallel scheduler"
# A serial run would never satisfy the rendezvous: proves the default is parallel.
reset_marks default
# shellcheck disable=SC2329
gate_support_tests() { suite "script/rendezvous_test.sh a b" "script/rendezvous_test.sh b a"; }
GATE_SUPPORT_JOBS=2 run_support_orchestration_tests >"$TMP/default.out" 2>&1 \
  || { cat "$TMP/default.out" >&2; fail "default mode did not run tests concurrently"; }

# 6. GATE_PARALLEL=0 runs start_parallel_step members inline and keeps a red.
run_step() { echo "inline $1" >>"$MARKS/steps"; [ "$1" != red ] || return 5; }
reset_marks steps
pid_a="unset"; pid_b="unset"
GATE_PARALLEL=0 start_parallel_step pid_a green true
[ -z "$pid_a" ] || fail "inline member left a pid"
status=0
GATE_PARALLEL=0 start_parallel_step pid_b red false || status=$?
[ "$status" = 5 ] || fail "inline member lost its red status (got $status)"
[ "$(cat "$MARKS/steps")" = "$(printf 'inline green\ninline red')" ] || fail "inline members did not run in order"
wait_parallel "$pid_a" "$pid_b" || fail "wait_parallel did not skip inline members"

echo "gate_parallel_test: PASS"
