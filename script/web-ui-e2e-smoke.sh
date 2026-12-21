#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROCESS_SUPERVISOR="${BEAMFALL_PROCESS_SUPERVISOR:-$ROOT/script/test-process-supervisor.py}"
active_supervisor_pid=""
active_supervisor_identity=""
active_supervisor_owner_pid=""
active_supervisor_control_open=0
active_supervisor_control_fd=0
launching_supervisor=0
pending_exit=0
watchdog_pid=""
exit_reason="exit"
cleanup_output=0
output_dir="${BEAMFALL_WEB_E2E_OUTPUT_DIR:-}"
pending_receipt=""
watchdog_reason_file=""
heartbeat_file=""
watchdog_dir=""
supervisor_identity_file=""
server_binary=""
preexisting_server_pids=""
receipt_file=""
publisher_file=""
build_reuse_dir=""
diagnostics_recorded=0
global_timeout_seconds=600
# CORE-0941: the runner fails a run that makes no progress, not one that is slow. The stall budget
# is the longest silence (no Playwright test or output event, see
# e2e/lib/progress-heartbeat-reporter.mjs) the run tolerates, builds included; the ceiling is the
# absolute backstop for a run that keeps emitting events but never finishes. A fixed wall clock
# false-redded passing runs at host load above 120.
runner_timeout_seconds="${BEAMFALL_WEB_E2E_RUNNER_TIMEOUT_SECONDS:-630}"
runner_ceiling_seconds="${BEAMFALL_WEB_E2E_RUNNER_CEILING_SECONDS:-2100}"
supervisor_cleanup_seconds="${BEAMFALL_WEB_E2E_SUPERVISOR_CLEANUP_SECONDS:-5}"
# CORE-1063: a watchdog timeout that fires while load1 per CPU is at or above this threshold is
# reported as load-attributed (exit 125, reason timeout-load) rather than as a hang (exit 124), so
# a red smoke on an oversubscribed host is not read as a product hang. Both still fail the run.
load_attribution_per_cpu="${BEAMFALL_WEB_E2E_LOAD_ATTRIBUTION_PER_CPU:-4}"

case "${runner_timeout_seconds}" in
  ''|*[!0-9]*|0)
    echo "BEAMFALL_WEB_E2E_RUNNER_TIMEOUT_SECONDS must be a positive integer" >&2
    exit 2
    ;;
esac
case "${runner_ceiling_seconds}" in
  ''|*[!0-9]*|0)
    echo "BEAMFALL_WEB_E2E_RUNNER_CEILING_SECONDS must be a positive integer" >&2
    exit 2
    ;;
esac
case "${supervisor_cleanup_seconds}" in
  ''|*[!0-9]*|0)
    echo "BEAMFALL_WEB_E2E_SUPERVISOR_CLEANUP_SECONDS must be a positive integer" >&2
    exit 2
    ;;
esac
if ! [[ "${load_attribution_per_cpu}" =~ ^[0-9]+([.][0-9]+)?$ ]]; then
  echo "BEAMFALL_WEB_E2E_LOAD_ATTRIBUTION_PER_CPU must be a non-negative number" >&2
  exit 2
fi

record_diagnostics() {
  local status="$1"
  {
    printf 'suite=smoke\n'
    printf 'status=%s\n' "${status}"
    printf 'reason=%s\n' "${exit_reason}"
    printf 'global_timeout_seconds=%s\n' "${global_timeout_seconds}"
    printf 'runner_timeout_seconds=%s\n' "${runner_timeout_seconds}"
    printf 'runner_ceiling_seconds=%s\n' "${runner_ceiling_seconds}"
    printf 'load_attribution_per_cpu=%s\n' "${load_attribution_per_cpu}"
    if [[ -r "${watchdog_reason_file}" ]]; then
      printf 'watchdog_reason=%s\n' "$(<"${watchdog_reason_file}")"
    fi
    printf 'server_binary=%s\n' "${server_binary}"
    printf 'active_supervisor_pid=%s\n' "${active_supervisor_pid}"
    printf 'active_supervisor_identity=%s\n' "${active_supervisor_identity}"
    printf 'process_inventory:\n'
    if [[ -n "${active_supervisor_pid}" ]]; then
      python3 -c '
import subprocess
import sys

owner = sys.argv[1]
try:
    result = subprocess.run(
        ["ps", "-axo", "pid=,ppid=,pgid=,stat=,command="],
        capture_output=True,
        text=True,
        errors="replace",
        timeout=2,
        check=False,
    )
except subprocess.TimeoutExpired:
    print("? ? ? ? <process inventory timed out>")
else:
    for line in result.stdout.splitlines():
        fields = line.split(None, 4)
        if fields and (fields[0] == owner or (len(fields) >= 2 and fields[1] == owner)):
            print(line)
' "${active_supervisor_pid}" || true
    fi
  } >>"${output_dir}/runner-diagnostics.txt"
}

stop_watchdog() {
  [[ -n "${watchdog_pid}" ]] || return 0
  kill -TERM "${watchdog_pid}" 2>/dev/null || true
  wait "${watchdog_pid}" 2>/dev/null || true
  watchdog_pid=""
}

stop_active_supervisor() {
  [[ -n "${active_supervisor_owner_pid}" ]] || return 0
  if [[ ${active_supervisor_control_open} -eq 1 ]]; then
    if [[ ${active_supervisor_control_fd} -eq 19 ]]; then
      printf 'T\n' >&19 2>/dev/null || true
      exec 19>&-
    else
      printf 'T\n' >&17 2>/dev/null || true
      exec 17>&-
    fi
    active_supervisor_control_open=0
    active_supervisor_control_fd=0
  fi
  wait "${active_supervisor_owner_pid}" 2>/dev/null || true
  active_supervisor_pid=""
  active_supervisor_identity=""
  active_supervisor_owner_pid=""
}

# On macOS, orphaned processes always reparent to PID 1 (launchd). On Linux, a
# child subreaper above this process (WSL's /init, systemd --user, or an outer
# test-process-supervisor.py) adopts orphans instead, so their PPID is that
# subreaper rather than 1. Probe the actual adopting PPID on Linux so orphaned
# leftover servers are still distinguished from live sibling servers.
orphan_reaper_pid() {
  if [[ "$(uname -s)" != Linux ]]; then
    printf '1\n'
    return 0
  fi
  local reaper
  reaper="$(python3 -c '
import os, time
r, w = os.pipe()
pid = os.fork()
if pid == 0:
    try:
        os.close(r)
        parent = os.getpid()
        grandchild = os.fork()
        if grandchild == 0:
            try:
                deadline = time.monotonic() + 2.0
                adopted = os.getppid()
                while adopted == parent and time.monotonic() < deadline:
                    time.sleep(0.005)
                    adopted = os.getppid()
                if adopted != parent:
                    os.write(w, f"{adopted}\n".encode())
            finally:
                os._exit(0)
        os.close(w)
    finally:
        os._exit(0)
os.close(w)
os.waitpid(pid, 0)
data = b""
while True:
    chunk = os.read(r, 64)
    if not chunk:
        break
    data += chunk
os.close(r)
text = data.decode("ascii", errors="ignore").strip()
print(text if text.isdigit() else "1")
' 2>/dev/null || true)"
  if [[ "${reaper}" =~ ^[0-9]+$ && "${reaper}" -gt 0 ]]; then
    printf '%s\n' "${reaper}"
  else
    printf '1\n'
  fi
}

# A timeout kills Playwright before its global teardown runs, and an e2e server that outlives its
# supervisor is re-parented to launchd on macOS or to PID 1 / the active Linux child subreaper
# (CORE-0941, CORE-1024). The binary path embeds this run's port, so match it exactly: a sibling
# gate on another port is never touched. A process already running that binary when this run began
# and still has a live non-reaper parent (a pinned BEAMFALL_E2E_PORT shared with another running
# gate) is not ours; only an orphaned one is a dead run's leftover.
server_binary_pids() {
  local only_live="${1:-}" reaper="1" candidates
  candidates="$(ps -ww -eo pid=,ppid=,command= 2>/dev/null \
    | awk -v bin="${server_binary}" '$3 == bin { print $1, $2 }' || true)"
  [[ -n "${candidates}" ]] || return 0
  if [[ "${only_live}" == live && "$(uname -s)" == Linux ]]; then
    reaper="$(orphan_reaper_pid)"
  fi
  printf '%s\n' "${candidates}" \
    | awk -v only_live="${only_live}" -v reaper="${reaper}" \
      'only_live != "live" || ($2 != 1 && $2 != reaper) { print $1 }' || true
}

reap_server_binary() {
  [[ -n "${server_binary}" ]] || return 0
  local leftover pid
  leftover=""
  for pid in $(server_binary_pids); do
    case " ${preexisting_server_pids} " in
      *" ${pid} "*) ;;
      *) leftover="${leftover:+${leftover} }${pid}" ;;
    esac
  done
  [[ -n "${leftover}" ]] || return 0
  # shellcheck disable=SC2086
  kill -TERM ${leftover} 2>/dev/null || true
  sleep 1
  # shellcheck disable=SC2086
  kill -KILL ${leftover} 2>/dev/null || true
  if [[ -n "${output_dir}" && -d "${output_dir}" ]]; then
    printf 'reaped_leftover_server_pids=%s\n' "${leftover//$'\n'/ }" \
      >>"${output_dir}/runner-diagnostics.txt"
  fi
}

cleanup() {
  local status=$?
  trap - EXIT INT TERM ALRM
  trap '' INT TERM ALRM
  set +e
  stop_watchdog
  if [[ ${status} -ne 0 && ${diagnostics_recorded} -eq 0 \
    && -n "${output_dir}" && -d "${output_dir}" ]]; then
    record_diagnostics "${status}"
    diagnostics_recorded=1
  fi
  stop_active_supervisor
  reap_server_binary
  if [[ -n "${pending_receipt}" ]]; then
    rm -f "${pending_receipt}"
  fi
  if [[ -n "${publisher_file}" ]]; then
    rm -f "${publisher_file}"
  fi
  if [[ -n "${build_reuse_dir}" ]]; then
    rm -rf "${build_reuse_dir}"
  fi
  if [[ -n "${watchdog_dir}" ]]; then
    rm -rf "${watchdog_dir}"
  fi
  if [[ ${cleanup_output} -eq 1 && ${status} -eq 0 ]]; then
    rm -rf "${output_dir}"
  elif [[ ${cleanup_output} -eq 1 ]]; then
    echo "Playwright artifacts kept at ${output_dir}" >&2
  fi
  exit "${status}"
}
trap cleanup EXIT

on_signal() {
  local status="$1" reason="$2"
  exit_reason="${reason}"
  if [[ ${launching_supervisor} -eq 1 ]]; then
    pending_exit="${status}"
    return
  fi
  exit "${status}"
}

trap 'on_signal 130 INT' INT
trap 'on_signal 143 TERM' TERM
on_watchdog() {
  local reason status
  reason="$(cat "${watchdog_reason_file}" 2>/dev/null || echo "no progress for ${runner_timeout_seconds}s")"
  echo "Playwright smoke runner watchdog: ${reason}; artifacts and process diagnostics will be retained" >&2
  if [[ "${reason}" == *"(load-attributed)"* ]]; then
    status=125
    exit_reason=timeout-load
  else
    status=124
    exit_reason=timeout
  fi
  if [[ ${launching_supervisor} -eq 1 ]]; then
    pending_exit="${status}"
    return
  fi
  if [[ -n "${output_dir}" && -d "${output_dir}" ]]; then
    # Snapshot the bound supervisor identity and inventory before containment;
    # killing/reaping it first would erase the evidence for this timeout.
    record_diagnostics "${status}"
    diagnostics_recorded=1
  fi
  stop_active_supervisor
  on_signal "${status}" "${exit_reason}"
}
trap on_watchdog ALRM

if [[ $# -ne 0 ]]; then
  echo "FAIL web-ui-e2e-smoke caller arguments are not supported expected=0 actual=$#" >&2
  exit 1
fi

cd "${ROOT}/internal/web/app"

export BEAMFALL_WEB_E2E_SUITE=smoke
if [[ -n "${BEAMFALL_E2E_URL:-}" ]]; then
  unset BEAMFALL_WEB_E2E_SMOKE_GATE
else
  export BEAMFALL_WEB_E2E_SMOKE_GATE=1
fi
export LANG=en_US.UTF-8
export LC_ALL=en_US.UTF-8
export TZ=UTC

# Gates in sibling worktrees run concurrently and each boots its own server, so
# a fixed port makes them collide. Ask the kernel for a free one unless the
# caller pinned it.
if [[ -z "${BEAMFALL_E2E_PORT:-}" ]]; then
  if [[ -n "${BEAMFALL_E2E_URL:-}" ]]; then
    BEAMFALL_E2E_PORT=8830
  else
    BEAMFALL_E2E_PORT="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{process.stdout.write(String(s.address().port));s.close()})')"
  fi
fi
export BEAMFALL_E2E_PORT
echo "[e2e] isolation: port=${BEAMFALL_E2E_PORT} auth=${ROOT}/internal/web/app/e2e/.auth/${BEAMFALL_E2E_PORT} binary=/tmp/beamfall-e2e-${BEAMFALL_E2E_PORT}"
if [[ -z "${BEAMFALL_E2E_URL:-}" ]]; then
  server_binary="/tmp/beamfall-e2e-${BEAMFALL_E2E_PORT}"
  preexisting_server_pids="$(server_binary_pids live | tr '\n' ' ')"
fi
# One web + server build per smoke: the first Playwright invocation stamps its
# build here and later ones reuse the binary only while global-setup's
# source-tree key and binary digest still match (any mismatch rebuilds). Always
# fresh, never inherited, so no stamp outlives or predates this run.
build_reuse_dir="$(mktemp -d "${TMPDIR:-/tmp}/beamfall-web-e2e-build.XXXXXX")"
export BEAMFALL_E2E_BUILD_REUSE_DIR="${build_reuse_dir}"

if [[ -z "${output_dir}" ]]; then
  output_dir="$(mktemp -d "${TMPDIR:-/tmp}/beamfall-web-e2e.XXXXXX")"
  cleanup_output=1
fi
mkdir -p "${output_dir}"

# Playwright empties its output directory before global setup, so the watchdog's files live in a
# directory of their own: a build that hangs before the output directory is recreated must still
# be caught.
watchdog_dir="$(mktemp -d "${TMPDIR:-/tmp}/beamfall-web-e2e-watchdog.XXXXXX")"
watchdog_reason_file="${watchdog_dir}/watchdog-reason.txt"
heartbeat_file="${watchdog_dir}/progress-heartbeat"
supervisor_identity_file="${watchdog_dir}/supervisor-identity"
rm -f -- "${watchdog_reason_file}"
: >"${heartbeat_file}"
export BEAMFALL_WEB_E2E_HEARTBEAT="${heartbeat_file}"

# Fires SIGALRM at the runner when the heartbeat file has not changed for the stall budget, or the
# ceiling passes. The reason lands in a file first so the trap and the diagnostics can name it.
python3 -c '
import os
import signal
import sys
import time

stall, ceiling, runner, heartbeat, reason, attribution = sys.argv[1:]
stall, ceiling, runner, attribution = float(stall), float(ceiling), int(runner), float(attribution)
started = time.time()
while True:
    time.sleep(0.25)
    now = time.time()
    try:
        last = max(started, os.stat(heartbeat).st_mtime)
    except OSError:
        last = started
    if now - last >= stall:
        message = f"no progress for {stall:.0f}s (stall budget)"
    elif now - started >= ceiling:
        message = f"still running after {ceiling:.0f}s (ceiling)"
    else:
        continue
    per_cpu = os.getloadavg()[0] / (os.cpu_count() or 1)
    if per_cpu >= attribution:
        message += f"; host load1 per CPU {per_cpu:.2f} >= {attribution:g} (load-attributed)"
    else:
        message += f"; host load1 per CPU {per_cpu:.2f} < {attribution:g} (hang)"
    try:
        with open(reason, "w", encoding="utf-8") as handle:
            handle.write(message + "\n")
    except OSError:
        pass  # the signal matters more than naming its reason
    os.kill(runner, signal.SIGALRM)
    break
' "${runner_timeout_seconds}" "${runner_ceiling_seconds}" "$$" \
  "${heartbeat_file}" "${watchdog_reason_file}" "${load_attribution_per_cpu}" &
watchdog_pid=$!

run_tracked() {
  local status=0 identity_ticks control_fifo
  # CORE-4778: the supervisor is a fresh python3 process, and on a gate host at
  # load ~50 it can take well over a second to publish its identity. Allow at
  # least 30s (3000 x 10ms); the loop still ends as soon as the identity appears
  # or the supervisor exits, so an unloaded run waits no longer than before.
  identity_ticks="${BEAMFALL_WEB_E2E_SUPERVISOR_IDENTITY_WAIT_TICKS:-3000}"
  case "${identity_ticks}" in ''|*[!0-9]*|0) identity_ticks=3000 ;; esac
  rm -f -- "${supervisor_identity_file}"
  control_fifo="${watchdog_dir}/supervisor-control"
  rm -f -- "${control_fifo}"
  mkfifo "${control_fifo}"
  launching_supervisor=1
  # The parent keeps an RDWR anchor so opening the helper's distinct O_RDONLY
  # endpoint can never block. The helper closes the inherited anchor before
  # exec, so parent death still delivers EOF. Both descriptors must be unused:
  # an inherited capacity lease is only one example of state we must preserve.
  if [[ "${BEAMFALL_GATE_CAPACITY_FD:-}" != 19 \
    && "${BEAMFALL_GATE_CAPACITY_FD:-}" != 18 \
    && ! -e /dev/fd/19 && ! -e /dev/fd/18 ]]; then
    exec 19<>"${control_fifo}"
    exec 18<"${control_fifo}"
    active_supervisor_control_fd=19
    python3 "${PROCESS_SUPERVISOR}" --owned-supervisor \
      "${supervisor_identity_file}" "${supervisor_cleanup_seconds}" \
      BEAMFALL_WEB_E2E_SMOKE_CHILD_PROCESS_SUPERVISED "$@" <&18 18<&- 19<&- &
    exec 18<&-
  elif [[ "${BEAMFALL_GATE_CAPACITY_FD:-}" != 17 \
    && "${BEAMFALL_GATE_CAPACITY_FD:-}" != 16 \
    && ! -e /dev/fd/17 && ! -e /dev/fd/16 ]]; then
    exec 17<>"${control_fifo}"
    exec 16<"${control_fifo}"
    active_supervisor_control_fd=17
    python3 "${PROCESS_SUPERVISOR}" --owned-supervisor \
      "${supervisor_identity_file}" "${supervisor_cleanup_seconds}" \
      BEAMFALL_WEB_E2E_SMOKE_CHILD_PROCESS_SUPERVISED "$@" <&16 16<&- 17<&- &
    exec 16<&-
  else
    launching_supervisor=0
    echo "FAIL web-ui-e2e-smoke has no reserved control descriptor" >&2
    return 1
  fi
  active_supervisor_owner_pid=$!
  active_supervisor_control_open=1
  # A deferred signal or watchdog keeps waiting on purpose: cleanup needs the
  # bound identity to record and signal the exact supervisor.
  while [[ ! -s "${supervisor_identity_file}" && "${identity_ticks}" -gt 0 ]] \
    && kill -0 "${active_supervisor_owner_pid}" 2>/dev/null; do
    sleep 0.01
    identity_ticks=$((identity_ticks - 1))
  done
  active_supervisor_identity=""
  if [[ -s "${supervisor_identity_file}" ]]; then
    active_supervisor_identity="$(<"${supervisor_identity_file}")"
  fi
  active_supervisor_pid="${active_supervisor_identity%%:*}"
  if ! [[ "${active_supervisor_identity}" =~ ^[0-9]+:[0-9]+$ ]]; then
    launching_supervisor=0
    stop_active_supervisor
    # A signal or watchdog deferred during launch keeps its own status.
    if [[ ${pending_exit} -ne 0 ]]; then
      exit "${pending_exit}"
    fi
    echo "FAIL web-ui-e2e-smoke supervisor did not publish a bound identity" >&2
    return 1
  fi
  launching_supervisor=0
  if [[ ${pending_exit} -ne 0 ]]; then
    exit "${pending_exit}"
  fi
  wait "${active_supervisor_owner_pid}" || status=$?
  if [[ ${active_supervisor_control_open} -eq 1 ]]; then
    if [[ ${active_supervisor_control_fd} -eq 19 ]]; then
      exec 19>&-
    else
      exec 17>&-
    fi
    active_supervisor_control_open=0
    active_supervisor_control_fd=0
  fi
  active_supervisor_pid=""
  active_supervisor_identity=""
  active_supervisor_owner_pid=""
  return "${status}"
}

provenance_file="${output_dir}/visual-parity-provenance.json"
rm -f -- "${provenance_file}"
export BEAMFALL_WEB_E2E_SMOKE_PROVENANCE="${provenance_file}"
# The UI state coverage reporter (CORE-1305) writes its per-row result here.
export BEAMFALL_WEB_E2E_UI_STATE_COVERAGE="${output_dir}/ui-state-coverage.json"
source_commit="$(git -C "$ROOT" rev-parse HEAD)"
# RENDER_PHASE pins workers=1 so the finish-parity rendering contract test
# (and every visual capture) sees the same deterministic scheduling here as in
# the phased runs below.
run_tracked env BEAMFALL_WEB_E2E_RENDER_PHASE=1 npm run e2e -- \
  --project unauth \
  --project viewer \
  --project player-desktop \
  --project player-mobile \
  --project manage \
  --project console \
  --project text-expansion \
  --project a11y-browser \
  --project auth-matrix \
  --project ui-states \
  --project ui-states-mobile \
  --project music \
  --output "${output_dir}" \
  --reporter "list,./e2e/lib/require-visual-parity-states.mjs,./e2e/lib/require-ui-state-coverage.mjs,./e2e/lib/progress-heartbeat-reporter.mjs"
if [[ ! -s "${provenance_file}" ]]; then
  echo "FAIL web-ui-e2e-smoke missing full-inventory provenance=${provenance_file}" >&2
  exit 1
fi
run_tracked node ./e2e/lib/validate-visual-parity-provenance.mjs "${provenance_file}"
current_commit="$(git -C "$ROOT" rev-parse HEAD)"
if [[ "${current_commit}" != "${source_commit}" ]]; then
  echo "FAIL web-ui-e2e-smoke source changed during run before=${source_commit} after=${current_commit}" >&2
  exit 1
fi


render_pattern="visual parity|ADR-0100 a11y real-browser parity pass|ADR-0034 text-expansion browser overflow arm|accessibility variant|finish parity rendering contract"
functional_pattern="console|manage|smoke|accessibility variant|non-English browser locale|auth boundary|auth matrix"

# Screenshot, reflow, and clipping checks share mutable server fixtures with
# the functional smoke. Run them first against a fresh harness and one worker;
# the remaining tests retain their normal parallelism against a second fresh
# harness. This makes the same target independent of finish-gate scheduling.
run_tracked env BEAMFALL_WEB_E2E_RENDER_PHASE=1 npm run e2e -- \
  --output "${output_dir}/render" \
  --grep "${render_pattern}" \
  "$@"
# The render catalog (catalog.spec.ts, CORE-0057) is not smoke inventory: its goldens assume a
# fresh harness, which `make ui-catalog` provides. Its state names ("console.*", "browse.managed",
# "pairing-mint.manager-code") match the functional pattern, so exclude the file here; otherwise those
# captures race the functional specs' writes (media, jobs, pairing codes) on the shared server.
run_tracked npm run e2e -- \
  --output "${output_dir}/functional" \
  --grep "${functional_pattern}" \
  --grep-invert "${render_pattern}|UI state inventory|catalog\.spec\.ts" \
  "$@"
# Publish here, inside the command that just completed the unfiltered run. The
# generic freshness recorder intentionally rejects green web-ui-e2e-smoke
# records so a copied provenance payload cannot be re-stamped at a newer HEAD.
evidence_dir="${RELEASE_NIGHTLY_EVIDENCE_DIR:-$ROOT/.agent-evidence/nightly-last-green}"
receipt_file="${evidence_dir}/web-ui-e2e-smoke.json"
timestamp="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
mkdir -p "${evidence_dir}"
pending_receipt="$(mktemp "${evidence_dir}/.web-ui-e2e-smoke.XXXXXX")"
publisher_file="$(mktemp "${TMPDIR:-/tmp}/beamfall-web-ui-publisher.XXXXXX")"
cat >"${publisher_file}" <<'PY'
import fcntl
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time

path, pending, lock_path, root, source_commit, timestamp, provenance_path = sys.argv[1:]
with open(provenance_path, encoding="utf-8") as source:
    provenance = json.load(source)
if not isinstance(provenance, dict):
    raise SystemExit("web-ui smoke provenance must be a JSON object")

def interrupted(signum, _frame):
    raise SystemExit(128 + signum)

def current_head():
    return subprocess.check_output(
        ["git", "-C", root, "rev-parse", "HEAD"], text=True
    ).strip()

for caught_signal in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
    signal.signal(caught_signal, interrupted)

installed = False
with open(lock_path, "a+", encoding="utf-8") as publication_lock:
    fcntl.flock(publication_lock, fcntl.LOCK_EX)
    try:
        head = current_head()
        if head != source_commit:
            raise SystemExit(
                f"FAIL web-ui-e2e-smoke source changed before publication "
                f"expected={source_commit} actual={head}"
            )
        with open(pending, "w", encoding="utf-8") as destination:
            json.dump(
                {
                    "commit": source_commit,
                    "sourceCommit": source_commit,
                    "repo": "beamfall",
                    "status": "green",
                    "tier": "web-ui-e2e-smoke",
                    "timestamp": timestamp,
                    "provenance": provenance,
                },
                destination,
                indent=2,
            )
            destination.write("\n")
        blocked_signals = {signal.SIGHUP, signal.SIGINT, signal.SIGTERM}
        previous_mask = signal.pthread_sigmask(signal.SIG_BLOCK, blocked_signals)
        try:
            os.replace(pending, path)
            if os.environ.get("BEAMFALL_WEB_E2E_SIGNAL_AFTER_REPLACE") == "1":
                os.kill(os.getpid(), signal.SIGTERM)
            installed = True
        finally:
            signal.pthread_sigmask(signal.SIG_SETMASK, previous_mask)
        barrier = os.environ.get("BEAMFALL_WEB_E2E_PUBLISH_BARRIER")
        if barrier:
            Path(f"{barrier}.ready").write_text(f"{os.getpid()}\n", encoding="utf-8")
            while not Path(f"{barrier}.go").exists():
                time.sleep(0.01)
        head = current_head()
        if head != source_commit:
            raise SystemExit(
                f"FAIL web-ui-e2e-smoke source changed at publication "
                f"expected={source_commit} actual={head}"
            )
    except BaseException:
        try:
            os.unlink(pending)
        except FileNotFoundError:
            pass
        if installed:
            try:
                os.unlink(path)
            except FileNotFoundError:
                pass
        raise
PY
run_tracked python3 "${publisher_file}" \
  "${receipt_file}" "${pending_receipt}" "${evidence_dir}/.web-ui-e2e-smoke.publish.lock" \
  "${ROOT}" "${source_commit}" "${timestamp}" "${provenance_file}"
rm -f "${publisher_file}"
publisher_file=""
pending_receipt=""
stop_watchdog
echo "${receipt_file}"
