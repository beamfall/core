#!/usr/bin/env bash
# shellcheck disable=SC2329 # Lifecycle helpers are reached through signal traps.
# web-ui-e2e-full.sh — full Playwright E2E suite over the embedded web UI.
#
# Runs ALL tests (no --grep filter), as opposed to the smoke slice in
# web-ui-e2e-smoke.sh which targets the subset marked for the fast gate.
# Intended for the release gate and nightly CI where full coverage is required.
#
# Usage: script/web-ui-e2e-full.sh [playwright flags...]
#
# Environment:
#   BEAMFALL_E2E_URL   if set, reuse an already-running server at that URL
#                      instead of booting a fresh one (see playwright.config.ts)
#   BEAMFALL_WEB_E2E_OUTPUT_DIR
#                      override the Playwright output/artifact directory
#
# Exit codes: 0 all tests pass, non-zero on any failure.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROCESS_SUPERVISOR="${ROOT}/script/test-process-supervisor.py"
cd "${ROOT}/internal/web/app"

suite="${BEAMFALL_WEB_E2E_SUITE:-full}"
case "${suite}" in
  smoke)
    global_timeout_seconds=600
    runner_timeout_seconds=630
    output_prefix=beamfall-web-e2e
    ;;
  full)
    global_timeout_seconds=1800
    runner_timeout_seconds=1830
    output_prefix=beamfall-web-e2e-full
    unset BEAMFALL_WEB_E2E_SMOKE_GATE
    ;;
  *)
    echo "unknown BEAMFALL_WEB_E2E_SUITE=${suite}" >&2
    exit 2
    ;;
esac
export BEAMFALL_WEB_E2E_SUITE="${suite}"
export BEAMFALL_WEB_E2E_RENDER_PHASE=1
export LANG=en_US.UTF-8
export LC_ALL=en_US.UTF-8
export TZ=UTC

# The shell deadline is a final backstop after Playwright's suite timeout. The
# focused lifecycle regression shortens it; production callers use the fixed
# values above.
runner_timeout_seconds="${BEAMFALL_WEB_E2E_RUNNER_TIMEOUT_SECONDS:-${runner_timeout_seconds}}"
case "${runner_timeout_seconds}" in
  ''|*[!0-9]*|0)
    echo "BEAMFALL_WEB_E2E_RUNNER_TIMEOUT_SECONDS must be a positive integer" >&2
    exit 2
    ;;
esac

cleanup_output=0
output_dir="${BEAMFALL_WEB_E2E_OUTPUT_DIR:-}"
if [[ -z "${output_dir}" ]]; then
  output_dir="$(mktemp -d "${TMPDIR:-/tmp}/${output_prefix}.XXXXXX")"
  cleanup_output=1
fi
mkdir -p "${output_dir}"

runner_pid=""
runner_pgid=""
runner_control_fd=0
runner_control_open=0
runner_group_file="${output_dir}/runner-process-group"
rm -f -- "${runner_group_file}"
runner_identity_file="${output_dir}/runner-owner-identity"
runner_control_fifo="${output_dir}/runner-owner-control"
rm -f -- "${runner_identity_file}" "${runner_control_fifo}"
exit_reason="exit"
timeout_marker="${output_dir}/runner-timeout"
rm -f -- "${timeout_marker}"

group_alive() {
  [[ -n "${1}" ]] && ! python3 "${ROOT}/script/test-process-supervisor.py" --group-retired "$1"
}

record_diagnostics() {
  local status="$1"
  {
    printf 'suite=%s\n' "${suite}"
    printf 'status=%s\n' "${status}"
    printf 'reason=%s\n' "${exit_reason}"
    printf 'global_timeout_seconds=%s\n' "${global_timeout_seconds}"
    printf 'runner_timeout_seconds=%s\n' "${runner_timeout_seconds}"
    printf 'runner_pid=%s\n' "${runner_pid}"
    printf 'runner_pgid=%s\n' "${runner_pgid}"
    printf 'process_inventory:\n'
    python3 -c '
import subprocess
import sys

group = sys.argv[1]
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
        if len(fields) >= 3 and fields[2] == group:
            print(line)
' "${runner_pgid}" || true
  } >>"${output_dir}/runner-diagnostics.txt"
}

resolve_runner_group() {
  local recorded=""
  [[ -z "${runner_pgid}" ]] || return 0
  [[ -s "${runner_group_file}" ]] || return 0
  recorded="$(<"${runner_group_file}")"
  # The trusted supervisor writes its newly-created child session before the
  # command receives control; the untrusted command never receives this path.
  [[ "${recorded}" =~ ^[0-9]+$ && "${recorded}" -gt 1 ]] || return 1
  runner_pgid="${recorded}"
}

stop_runner_owner() {
  [[ -n "${runner_pid}" ]] || return 0
  if [[ "${runner_control_open}" -eq 1 ]]; then
    if [[ "${runner_control_fd}" -eq 19 ]]; then
      printf 'T\n' >&19 2>/dev/null || true
      exec 19>&-
    else
      printf 'T\n' >&17 2>/dev/null || true
      exec 17>&-
    fi
    runner_control_open=0
    runner_control_fd=0
  fi
  # The owner is the supervisor's sole waiter. Waiting for the Bash job never
  # signals a numeric PID and therefore cannot target a reused process.
  wait "${runner_pid}" 2>/dev/null || true
  runner_pid=""
}

retire_runner_group() {
  local kill_ticks kill_wait_seconds kill_deadline
  resolve_runner_group || {
    echo "Playwright runner recorded an invalid process group" >&2
    return 1
  }
  stop_runner_owner
  resolve_runner_group || return 1

  if [[ -n "${runner_pgid}" ]]; then
    kill_ticks="${BEAMFALL_WEB_E2E_KILL_WAIT_TICKS:-40}"
    case "${kill_ticks}" in ''|*[!0-9]*) kill_ticks=40 ;; esac
    # KILL_WAIT_TICKS historically described 0.05-second polls. The retirement
    # probe can now spend a bounded interval proving a zombie-only group, so a
    # counter would multiply that inspection cost into the cleanup deadline.
    # Preserve the configured wall-clock budget instead.
    kill_wait_seconds=$(((kill_ticks + 19) / 20))
    kill_deadline=$((SECONDS + kill_wait_seconds))
    while [[ "${SECONDS}" -lt "${kill_deadline}" ]] && group_alive "${runner_pgid}"; do
      sleep 0.05
    done
    if group_alive "${runner_pgid}"; then
      echo "Playwright runner process group ${runner_pgid} survived cleanup" >&2
      return 1
    fi
  fi
  runner_pgid=""
}

cleanup() {
  local status=$? cleanup_status=0
  trap - EXIT INT TERM ALRM
  trap '' INT TERM ALRM
  set +e
  if [[ "${status}" -ne 0 ]]; then
    record_diagnostics "${status}"
  fi
  retire_runner_group || cleanup_status=$?
  if [[ "${status}" -eq 0 && "${cleanup_status}" -ne 0 ]]; then
    status="${cleanup_status}"
    exit_reason=cleanup
    record_diagnostics "${status}"
  fi
  if [[ "${cleanup_output}" -eq 1 && "${status}" -eq 0 ]]; then
    rm -rf "${output_dir}"
  elif [[ "${cleanup_output}" -eq 1 ]]; then
    echo "Playwright artifacts kept at ${output_dir}" >&2
  fi
  exit "${status}"
}

trap cleanup EXIT
trap 'exit_reason=INT; exit 130' INT
trap 'exit_reason=TERM; exit 143' TERM

mkfifo "${runner_control_fifo}"
# Keep a parent-only RDWR anchor so the helper's distinct read endpoint never
# blocks during launch. The helper closes both inherited fixed descriptors;
# EOF or an explicit T then transfers cleanup to its exact unreaped child.
if [[ "${BEAMFALL_GATE_CAPACITY_FD:-}" != 19 \
  && "${BEAMFALL_GATE_CAPACITY_FD:-}" != 18 \
  && ! -e /dev/fd/19 && ! -e /dev/fd/18 ]]; then
  exec 19<>"${runner_control_fifo}"
  exec 18<"${runner_control_fifo}"
  runner_control_fd=19
  BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_SECONDS="${runner_timeout_seconds}" \
  BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_MARKER="${timeout_marker}" \
  BEAMFALL_PROCESS_SUPERVISOR_SESSION_FILE="${runner_group_file}" \
  python3 "${PROCESS_SUPERVISOR}" --owned-supervisor \
    "${runner_identity_file}" 5 \
    BEAMFALL_WEB_E2E_FULL_PROCESS_SUPERVISED \
    npm run e2e -- --output "${output_dir}" "$@" <&18 18<&- 19<&- &
  exec 18<&-
elif [[ "${BEAMFALL_GATE_CAPACITY_FD:-}" != 17 \
  && "${BEAMFALL_GATE_CAPACITY_FD:-}" != 16 \
  && ! -e /dev/fd/17 && ! -e /dev/fd/16 ]]; then
  exec 17<>"${runner_control_fifo}"
  exec 16<"${runner_control_fifo}"
  runner_control_fd=17
  BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_SECONDS="${runner_timeout_seconds}" \
  BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_MARKER="${timeout_marker}" \
  BEAMFALL_PROCESS_SUPERVISOR_SESSION_FILE="${runner_group_file}" \
  python3 "${PROCESS_SUPERVISOR}" --owned-supervisor \
    "${runner_identity_file}" 5 \
    BEAMFALL_WEB_E2E_FULL_PROCESS_SUPERVISED \
    npm run e2e -- --output "${output_dir}" "$@" <&16 16<&- 17<&- &
  exec 16<&-
else
  echo "Playwright runner has no reserved control descriptor" >&2
  exit 1
fi
runner_pid=$!
runner_control_open=1

launch_barrier="${BEAMFALL_WEB_E2E_FULL_LAUNCH_BARRIER:-}"
if [[ -n "${launch_barrier}" ]]; then
  : >"${launch_barrier}.ready"
  while [[ ! -e "${launch_barrier}.go" ]]; do sleep 0.01; done
fi

launch_ticks=100
while [[ ! -s "${runner_group_file}" && "${launch_ticks}" -gt 0 ]] && kill -0 "${runner_pid}" 2>/dev/null; do
  sleep 0.01
  launch_ticks=$((launch_ticks - 1))
done
if ! resolve_runner_group || [[ -z "${runner_pgid}" ]]; then
  exit_reason=launch
  echo "Playwright runner failed to establish an isolated process group" >&2
  exit 1
fi

runner_status=0
wait "${runner_pid}" || runner_status=$?
if [[ "${runner_control_open}" -eq 1 ]]; then
  if [[ "${runner_control_fd}" -eq 19 ]]; then exec 19>&-; else exec 17>&-; fi
  runner_control_open=0
  runner_control_fd=0
fi
runner_pid=""
if [[ -e "${timeout_marker}" ]]; then
  exit_reason=timeout
  echo "Playwright runner exceeded ${runner_timeout_seconds}s; artifacts and process diagnostics will be retained" >&2
  exit 124
fi
exit "${runner_status}"
