#!/usr/bin/env bash
# The gate: everything that must be green before a commit ships.
# Canonical name table: tools/gate/gate.sh (= make gate).
GATE_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
if [ "${BEAMFALL_GATE_FIXTURE_GUARDED:-0}" != 1 ]; then
  exec python3 "$GATE_ROOT/script/gate-fixture-guard.py" -- "$0" "$@"
fi
if [ "${BEAMFALL_GATE_CAPACITY_HELD:-0}" != 1 ]; then
  GATE_CAPACITY="$GATE_ROOT/script/gate-capacity.py"
  if [ ! -f "$GATE_CAPACITY" ]; then
    GATE_INVOCATION_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || true)"
    GATE_CAPACITY="$GATE_INVOCATION_ROOT/script/gate-capacity.py"
  fi
  [ -f "$GATE_CAPACITY" ] || {
    echo "gate capacity coordinator missing: $GATE_CAPACITY" >&2
    exit 2
  }
  export BEAMFALL_GATE_CAPACITY_HELD=1
  exec python3 "$GATE_CAPACITY" -- "$0" "$@"
fi
if [ "${GATE_PROCESS_SUPERVISED:-0}" != 1 ]; then
  GATE_PROCESS_SUPERVISOR="${GATE_PROCESS_SUPERVISOR:-$GATE_ROOT/script/test-process-supervisor.py}"
  [ -f "$GATE_PROCESS_SUPERVISOR" ] || {
    echo "gate process supervisor missing: $GATE_PROCESS_SUPERVISOR" >&2
    exit 2
  }
  export GATE_PROCESS_SUPERVISOR
  exec python3 "$GATE_PROCESS_SUPERVISOR" GATE_PROCESS_SUPERVISED "$0" "$@"
fi
set -euo pipefail
cd "$GATE_ROOT"
# Set to 1 only immediately before an intentional successful exit. On /bin/bash
# 3.2 `$?` reads 0 inside an EXIT trap after a `set -u` abort, so the trap
# cannot trust a zero status unless this sentinel confirms the exit was ours
# (CORE-0989).
GATE_EXIT_OK=0
# Wall-time vs metric-sum verification (GATE-OUTER-COORDINATION-1)
# BEFORE da43f26b: wall 1752.065426s vs terminal-metric sum 1025.000000s (56 rows) -> discrepancy 727.065426s (41.50%)
# AFTER  769b06f5: wall 2505.540252s vs terminal-metric sum 2524.797579s (68 rows; 3 fail rows are the
#   coordinator's own selftest fixtures fired in a sub-second burst right after the real passing rows)
#   -> discrepancy 19.257327s (0.77%); reduced 97.35%, driven by the three outer checks (release-workflow-pins
#   0.31s, vuln-check 3.16s, contract-registry 0.10s) plus the pre-gate web smoke (185.20s) now recorded under
#   the supervisor; residual ~19s is overlapping-lane double counting plus wrapper overhead.
export GATE_RUN_ID="${GATE_RUN_ID:-direct-$$}"

configure_sandbox_go() {
  [ -n "${CODEX_SANDBOX:-}" ] || return 0
  export GOCACHE="${GOCACHE:-${TMPDIR:-/tmp}/beamfall-go-build}"
  if [ -n "${CODEX_SANDBOX_NETWORK_DISABLED:-}" ]; then
    export GOPROXY="${GATE_SANDBOX_GOPROXY:-${GOPROXY:-off}}"
  fi
}

configure_sandbox_go

# Every top-level gate job owns one process group. Nested wrappers inherit that
# group, keeping the complete descendant tree visible to the coordinator's
# cleanup trap without creating process groups known only to subshells.

gate_signal_group() {
  local signal="$1" group="$2"
  [ -n "$group" ] || return 0
  kill -s "$signal" -- "-$group" 2>/dev/null || true
}

# GATE-PREFLIGHT-1: the cheap preflight lane (GATE_PREFLIGHT=1, i.e.
# `make gate-preflight`) runs a strict subset of this gate, so its evidence must
# never be readable as a full-gate receipt. Every evidence writer keys its kind
# and its record path off this one name.
gate_evidence_kind() {
  if [ "${GATE_PREFLIGHT:-0}" = "1" ]; then
    printf 'make-gate-preflight'
  else
    printf 'make-gate'
  fi
}

GATE_OWNED_GROUPS=""
# "pgid=owner" pairs naming the step or lane that registered each group, so a
# residual group found at exit can be attributed (CORE-0845).
GATE_GROUP_OWNERS=""
# Parallel steps started and not yet reported, and whether one has failed.
GATE_PARALLEL_RUNNING=""
GATE_PARALLEL_FAILED=0
GATE_ABORT_RECORDED=0
GATE_FULL_RSS_TRACKER_PID=""
GATE_FULL_RSS_FILE=""
GATE_FULL_RSS_STOP_FILE=""
GATE_FULL_STARTED_NS=""
GATE_HOST_PHYSICAL_KB=0
GATE_HOST_AVAILABLE_KB=0
GATE_HOST_SWAP_TOTAL_KB=0

gate_group_alive() {
  kill -0 -- "-$1" 2>/dev/null
}

gate_group_inventory() {
  local group="$1"
  if [ -f "${GATE_PROCESS_SUPERVISOR:-}" ]; then
    python3 "$GATE_PROCESS_SUPERVISOR" --inventory-group "$group" >&2 || true
    # A bare return in a failed EXIT trap can reuse the trap's failure status.
    return 0
  fi
  printf 'PID PPID PGID SID COMMAND\n' >&2
  { ps -ax -o pid=,ppid=,pgid=,sid=,command= 2>/dev/null || true; } \
    | awk -v group="$group" '$3 == group' >&2 || true
}

# Name each live member of a group as "pid=P age=ETIME command=C" so a residual
# group fails with what survived and how long it ran, not a bare pgid or count
# (CORE-0845). Prints "no live member" when the group emptied while being read.
gate_group_members() {
  local group="$1" owner="${2:-unknown}" rows
  rows="$({ ps -ax -o pid=,pgid=,etime=,command= 2>/dev/null || true; } \
    | awk -v group="$group" '$2 == group {
        pid = $1; age = $3; $1 = ""; $2 = ""; $3 = ""; sub(/^ +/, "")
        printf "  pgid=%s pid=%s age=%s command=%s\n", group, pid, age, $0
      }' || true)"
  if [ -n "$rows" ]; then
    printf 'residual process group %s (owner: %s):\n%s\n' "$group" "$owner" "$rows"
  else
    printf 'residual process group %s (owner: %s): no live member left to name\n' "$group" "$owner"
  fi
}

gate_register_group() {
  local group="$1" owner="${2:-}" held
  for held in ${GATE_OWNED_GROUPS:-}; do [ "$held" = "$group" ] && return 0; done
  GATE_OWNED_GROUPS="$GATE_OWNED_GROUPS $group"
  # Owner names hold no whitespace so the list stays word-splittable.
  owner="$(printf '%s' "$owner" | tr -c '[:alnum:]._:/+-' '_')"
  [ -z "$owner" ] || GATE_GROUP_OWNERS="$GATE_GROUP_OWNERS $group=$owner"
}

gate_group_owner() {
  local target="$1" pair
  for pair in ${GATE_GROUP_OWNERS:-}; do
    [ "${pair%%=*}" = "$target" ] && { printf '%s' "${pair#*=}"; return 0; }
  done
  printf 'unknown'
}

gate_unregister_group() {
  local target="$1" held kept=""
  for held in ${GATE_OWNED_GROUPS:-}; do
    [ "$held" = "$target" ] || kept="$kept $held"
  done
  GATE_OWNED_GROUPS="$kept"
  # Drop the owner too: a reused group id must not inherit a stale owner.
  kept=""
  for held in ${GATE_GROUP_OWNERS:-}; do
    [ "${held%%=*}" = "$target" ] || kept="$kept $held"
  done
  GATE_GROUP_OWNERS="$kept"
}

gate_group_is_registered() {
  local target="$1" held
  for held in ${GATE_OWNED_GROUPS:-}; do [ "$held" = "$target" ] && return 0; done
  return 1
}

# A command can exit while one of its helpers remains in the command's process
# group. The wrapper PID is already reaped at that point, so `jobs -p` no longer
# reports the group. Retain explicit ownership until the whole group is gone.
# Return 0 for an already-empty group, 2 when a residual group was reaped, and 1
# when it could not be made quiescent (the caller keeps it registered for EXIT).
gate_retire_group() {
  local group="$1" ticks
  if ! gate_group_alive "$group"; then
    gate_unregister_group "$group"
    return 0
  fi
  gate_signal_group TERM "$group"
  gate_signal_group CONT "$group"
  ticks="${GATE_TERM_GRACE_TICKS:-20}"
  case "$ticks" in ''|*[!0-9]*) ticks=20 ;; esac
  while [ "$ticks" -gt 0 ] && gate_group_alive "$group"; do
    sleep 0.05
    ticks=$((ticks - 1))
  done
  if gate_group_alive "$group"; then gate_signal_group KILL "$group"; fi
  ticks="${GATE_KILL_WAIT_TICKS:-40}"
  case "$ticks" in ''|*[!0-9]*) ticks=40 ;; esac
  while [ "$ticks" -gt 0 ] && gate_group_alive "$group"; do
    sleep 0.05
    ticks=$((ticks - 1))
  done
  if gate_group_alive "$group"; then return 1; fi
  gate_unregister_group "$group"
  return 2
}

gate_cleanup_children() {
  local status=$? group held duplicate any attempt ticks full_rss_status=0
  local had_residual=0 survivors="" residual_members=""
  # Fixtures that source this function without the sentinel leave it unset.
  if [ "$status" -eq 0 ] && [ "${GATE_EXIT_OK-1}" = 0 ]; then
    echo "ERROR gate aborted without a successful exit (bash 3.2 reports status 0 in an EXIT trap after a set -u abort)" >&2
    status=1
  fi
  local groups=()
  trap - EXIT INT TERM
  # Bash 3.2 treats an empty declared array as unbound under `set -u`.
  set +u

  for group in ${GATE_OWNED_GROUPS:-}; do
    [ -n "$group" ] && groups[${#groups[@]}]="$group"
  done
  while IFS= read -r group; do
    [ -n "$group" ] || continue
    duplicate=0
    for held in "${groups[@]}"; do [ "$held" = "$group" ] && duplicate=1; done
    [ "$duplicate" -eq 1 ] || groups[${#groups[@]}]="$group"
  done < <(jobs -p 2>/dev/null || true)

  for group in "${groups[@]}"; do
    if gate_group_alive "$group"; then
      had_residual=1
      # Inventory on a green exit too: the residual group is otherwise
      # unattributable once cleanup reaps it (CORE-0845).
      if [ "$status" -ne 0 ]; then
        printf 'gate failure process inventory for group %s (owner: %s):\n' \
          "$group" "$(gate_group_owner "$group")" >&2
      else
        printf 'gate residual process inventory for group %s (owner: %s):\n' \
          "$group" "$(gate_group_owner "$group")" >&2
      fi
      gate_group_inventory "$group"
      # Capture names before the reap below removes them.
      residual_members="$residual_members$(gate_group_members "$group" "$(gate_group_owner "$group")")
"
    fi
  done
  # Bash can print asynchronous termination notices while polling, before
  # wait would redirect them. Inventories and survivor diagnostics stay outside.
  {
    for group in "${groups[@]}"; do gate_signal_group TERM "$group"; done
    # SIGTERM remains pending for stopped processes. Resume the group so default
    # handlers and TERM traps can run during the grace period.
    for group in "${groups[@]}"; do gate_signal_group CONT "$group"; done
    ticks="${GATE_TERM_GRACE_TICKS:-20}"
    case "$ticks" in ''|*[!0-9]*) ticks=20 ;; esac
    for attempt in $(seq 1 "$ticks"); do
      any=0
      for group in "${groups[@]}"; do
        if gate_group_alive "$group"; then
          any=1
          break
        fi
      done
      [ "$any" -eq 1 ] || break
      sleep 0.05
    done
    for group in "${groups[@]}"; do gate_signal_group KILL "$group"; done
    # KILL delivery is asynchronous and grandchildren are reaped by their new
    # parent after the visible wrapper dies. Do not return while the process group
    # is still observable: a replacement coordinator could otherwise overlap it.
    ticks="${GATE_KILL_WAIT_TICKS:-40}"
    case "$ticks" in ''|*[!0-9]*) ticks=40 ;; esac
    for attempt in $(seq 1 "$ticks"); do
      any=0
      for group in "${groups[@]}"; do
        if gate_group_alive "$group"; then
          any=1
          break
        fi
      done
      [ "$any" -eq 1 ] || break
      sleep 0.05
    done
    for group in "${groups[@]}"; do wait "$group" || true; done
  } 2>/dev/null
  for group in "${groups[@]}"; do
    gate_group_alive "$group" && survivors="$survivors $group"
  done
  # A gate that reds before its overlapped lanes are joined never reaches
  # retire_lane, so drop the lane handoff dir here too.
  [ -z "${GATE_LANE_DIR:-}" ] || rm -rf "$GATE_LANE_DIR"
  if [ -n "$survivors" ]; then
    echo "ERROR gate cleanup could not reap process groups:${survivors}" >&2
    for group in $survivors; do
      gate_group_inventory "$group"
      gate_group_members "$group" "$(gate_group_owner "$group")" >&2
    done
    [ "$status" -ne 0 ] || status=1
  elif [ "$had_residual" -eq 1 ] && [ "$status" -eq 0 ]; then
    echo "ERROR gate reached successful exit with residual process groups:" >&2
    printf '%s' "$residual_members" >&2
    status=1
  fi
  gate_full_rss_stop "$status" || full_rss_status=$?
  [ "$status" -ne 0 ] || status="$full_rss_status"
  exit "$status"
}

trap gate_cleanup_children EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

format_command() {
  local out="" arg
  for arg in "$@"; do
    printf -v out '%s%q ' "$out" "$arg"
  done
  printf '%s' "${out% }"
}

gate_monotonic_ns() {
  # Python 3.9's macOS monotonic_ns() has a process-local epoch; gate timers
  # sample in separate Python processes, so use the shared OS monotonic clock.
  python3 -c 'import time; print(time.clock_gettime_ns(time.CLOCK_MONOTONIC))'
}

gate_elapsed_ns() {  # gate_elapsed_ns <monotonic-start-ns>
  python3 - "$1" <<'PY'
import sys
import time

elapsed_ns = time.clock_gettime_ns(time.CLOCK_MONOTONIC) - int(sys.argv[1])
if elapsed_ns <= 0:
    raise SystemExit("monotonic gate timer did not advance")
print(elapsed_ns)
PY
}

gate_release_mode() {
  [[ "${GATE_MODE:-}" == "release" || "${GITHUB_WORKFLOW:-}" == "release-gate" ]]
}

# feature_coverage_ratchet runs the ADR-0121 coverage ratchet. CORE-4787: a
# core-only checkout (the clean-checkout canary) sets ALLOW_MISSING_NATIVE_REPOS=1;
# featurecheck then skips the unticketed ceiling of a surface whose sibling root
# is absent instead of failing it as a missing checkout. Release mode refuses
# that waiver, as ui-catalog-native-evidence-check does.
feature_coverage_ratchet() {
  local args=(-ratchet testing/feature-coverage-ratchet.json -strict-areas api,ingest,legal,onboarding)
  if [[ "${ALLOW_MISSING_NATIVE_REPOS:-0}" == 1 ]]; then
    if gate_release_mode; then
      echo "ERROR: release mode cannot waive missing native repos (ALLOW_MISSING_NATIVE_REPOS=1)" >&2
      return 1
    fi
    args+=(-allow-missing-repos)
    echo "WARNING: ALLOW_MISSING_NATIVE_REPOS=1: the coverage ratchet skips the unticketed ceiling of any surface whose sibling root is absent" >&2
  fi
  # The step log and rerun hint show only this function's name; print the command.
  echo "+ go run ./cmd/featurecheck ${args[*]}" >&2
  go run ./cmd/featurecheck "${args[@]}"
}

validate_gate_mode() {
  case "${GATE_MODE:-}" in
    ""|normal|release) ;;
    *) echo "ERROR: GATE_MODE must be normal or release" >&2; return 1 ;;
  esac
  if [[ "${GITHUB_WORKFLOW:-}" == "release-gate" && "${GATE_MODE:-}" == "normal" ]]; then
    echo "ERROR: release-gate workflow cannot disable release mode" >&2
    return 1
  fi
}

# --- per-step peak RSS ------------------------------------------------------
#
# `gate_metric` already recorded elapsed wall time per step; peak RSS was not
# measured at all. Every owned process group here (a run_step command, a
# parallel-batch member, or a prestarted lane) was itself started with job
# control (`set -m`) as its own fork, so the group id equals its leader pid —
# the same fact gate_register_group's callers already rely on. That means
# `ps -g <pgid>` enumerates exactly that step's live process tree, so summing
# its RSS is a per-step measurement, not a host-wide one.

gate_rss_sample_kb() {  # gate_rss_sample_kb <pgid> -> summed RSS in KB, or 0
  local pgid="$1" sum
  sum="$(ps -o rss= -g "$pgid" 2>/dev/null | awk '{s+=$1} END{print s+0}')" || sum=0
  case "$sum" in ''|*[!0-9]*) sum=0 ;; esac
  printf '%s' "$sum"
}

gate_rss_sample_session_kb() {  # gate_rss_sample_session_kb <sid> -> summed RSS in KB, or 0
  local sid="$1" sum
  sum="$(ps -ax -o sess=,rss= 2>/dev/null \
    | awk -v sid="$sid" '$1 == sid {s+=$2} END{print s+0}')" || sum=0
  case "$sum" in ''|*[!0-9]*) sum=0 ;; esac
  printf '%s' "$sum"
}

# macOS `ps -o sess=` prints 0 for every process, so a session sum there is the
# whole host's RSS. The full-run recorder falls back to the process tree rooted
# at the gate shell instead (descendants that reparent away are not counted).
gate_rss_sample_tree_kb() {  # gate_rss_sample_tree_kb <root-pid> -> summed RSS in KB, or 0
  local root="$1" sum
  sum="$(ps -ax -o pid=,ppid=,rss= 2>/dev/null | awk -v root="$root" '
    { pid[NR] = $1; ppid[NR] = $2; rss[NR] = $3 }
    END {
      tree[root] = 1
      do {
        grew = 0
        for (i = 1; i <= NR; i++)
          if (!(pid[i] in tree) && (ppid[i] in tree)) { tree[pid[i]] = 1; grew = 1 }
      } while (grew)
      for (i = 1; i <= NR; i++) if (pid[i] in tree) s += rss[i]
      print s + 0
    }')" || sum=0
  case "$sum" in ''|*[!0-9]*) sum=0 ;; esac
  printf '%s' "$sum"
}

# Starts a background sampler that polls a process group (or, for the full-gate
# recorder, the whole supervised session) every 0.2s and tracks the
# running maximum in a file (renamed in atomically, so a cross-process reader
# such as join_lane never sees a torn write), so a step whose peak occurs
# mid-run (not at exit) is still captured. pid_var/file_var are set (by name,
# via printf -v) to the tracker's own pid and the file the peak ends up in; an
# explicit 4th argument reuses a caller-owned path instead of a private tmp
# file, for a lane whose peak has to survive into a different process. The
# optional stop file terminates a session sampler whose root shell remains live.
#
# The tracker's own fork is force-isolated into a NEW process group via a
# local `set -m` toggle, regardless of the caller's ambient group. A run_step
# command nested inside an already-owned group (a parallel-batch member) is
# ITSELF a member of the group being watched; backgrounding the tracker there
# without this toggle would join it to that same group under `set +m`, and
# then `gate_group_alive` would never see the group die (the tracker is part
# of what keeps it "alive"), hanging the tracker forever on its own exit
# condition. Verified on a copy: without the toggle this deadlocks; with it,
# the tracker gets a distinct pgid and reports the correct peak.
gate_rss_track_start() {  # gate_rss_track_start <target> <pid_var> <file_var> [outfile] [stopfile] [scope]
  local target="$1" pid_var="$2" file_var="$3" outfile="${4:-}" stopfile="${5:-}"
  local scope="${6:-group}"
  [ -n "$outfile" ] || outfile="$(mktemp)"
  printf '0' >"$outfile"
  set -m
  (
    set +e
    peak=0
    while { [ "$scope" != group ] || gate_group_alive "$target"; } \
      && { [ -z "$stopfile" ] || [ ! -s "$stopfile" ]; }; do
      case "$scope" in
        session) cur="$(gate_rss_sample_session_kb "$target")" ;;
        tree) cur="$(gate_rss_sample_tree_kb "$target")" ;;
        *) cur="$(gate_rss_sample_kb "$target")" ;;
      esac
      [ "$cur" -gt "$peak" ] 2>/dev/null && peak="$cur"
      printf '%s' "$peak" >"$outfile.partial" 2>/dev/null
      mv -f "$outfile.partial" "$outfile" 2>/dev/null
      sleep 0.2
    done
  ) >/dev/null 2>&1 &
  printf -v "$pid_var" '%s' "$!"
  # Still waitable by PID, but absent from the job table: an interrupted gate
  # retires the watched group and lets the sampler exit without Bash emitting a
  # misleading asynchronous "Terminated" notice. The outer process supervisor
  # remains the fallback containment boundary if group retirement itself fails.
  disown "$!" 2>/dev/null || true
  set +m
  printf -v "$file_var" '%s' "$outfile"
}

# Reaps the tracker. No explicit kill: by the time a caller stops the tracker
# the group it watches is already dead, so its own loop is about to exit on
# its own; killing it here would just make bash print an async "Terminated"
# job notice that has nothing to do with the gate's own status.
#
# MUST be called as a plain statement, never via `$(...)`: `wait` only reaps a
# PID that is a direct child of the shell calling it, and a command
# substitution runs in its own forked subshell.
gate_rss_track_stop() {  # gate_rss_track_stop <tracker_pid>
  local tpid="$1"
  wait "$tpid" 2>/dev/null || true
}

# gate_rss_read_peak <outfile> -> peak KB. Safe to call via `$(...)`: it only
# reads a file, no `wait`.
gate_rss_read_peak() {
  local outfile="$1" peak
  peak="$(cat "$outfile" 2>/dev/null)" || peak=0
  case "$peak" in ''|*[!0-9]*) peak=0 ;; esac
  printf '%s' "$peak"
}

gate_metric() {
  local step="$1" status="$2" exit_code="$3" elapsed_ns="$4" command="$5" peak_rss_kb="${6:-0}" refused_skip=0
  local run_id="${GATE_RUN_ID:-direct-$$}"
  if [[ "$status" == "skip" && "$command" == scope:* ]] && gate_release_mode; then
    status="fail"
    exit_code=1
    command="mandatory release step cannot skip ($command)"
    refused_skip=1
  fi
  case "$peak_rss_kb" in ''|*[!0-9]*) peak_rss_kb=0 ;; esac
  local dir="${AGENT_EVIDENCE_DIR:-$PWD/.agent-evidence}"
  if [ ! -d "$dir" ] && ! mkdir -p "$dir" 2>/dev/null; then
    if [[ "$refused_skip" -eq 1 ]]; then
      echo "ERROR: mandatory release step skipped without writable evidence: $step" >&2
      return 1
    fi
    return 0
  fi
  local wrote=1
  python3 - "$dir/gate-runs.jsonl" "$step" "$status" "$exit_code" "$elapsed_ns" "$command" "$peak_rss_kb" "$run_id" "$(gate_evidence_kind)" <<'PY' || wrote=0
import datetime as dt
import json
import sys

jsonl, step, status, exit_code, elapsed_ns, command, peak_rss_kb, run_id, kind = sys.argv[1:]
elapsed_ns = int(elapsed_ns)
payload = {
    "type": "gate_step",
    "kind": kind,
    "run_id": run_id,
    "step": step,
    "status": status,
    "exit_code": int(exit_code),
    "elapsed_s": elapsed_ns // 1_000_000_000,
    "elapsed_ns": elapsed_ns,
    "peak_rss_kb": int(peak_rss_kb),
    "command": command,
    "timestamp_utc": dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ"),
}
with open(jsonl, "a", encoding="utf-8") as f:
    f.write(json.dumps(payload, sort_keys=True, separators=(",", ":")) + "\n")
PY
  # A writable directory does not guarantee a writable row: `gate-runs.jsonl`
  # can be unwritable or not a regular file. Release evidence that silently
  # records nothing is the vacuity this gate exists to refuse; local runs keep
  # treating metrics as best-effort.
  if [[ "$wrote" -eq 0 ]] && gate_release_mode; then
    echo "ERROR: release evidence row could not be written: $step" >&2
    return 1
  fi
  if [[ "$refused_skip" -eq 1 ]]; then
    echo "ERROR: mandatory release step skipped: $step" >&2
    return 1
  fi
}

gate_host_memory_snapshot() {  # physical-kb available-kb swap-total-kb
  python3 - <<'PY'
import os
from pathlib import Path
import re
import subprocess
import sys

physical_kb = os.sysconf("SC_PAGE_SIZE") * os.sysconf("SC_PHYS_PAGES") // 1024
available_kb = 0
swap_total_kb = 0
if sys.platform == "darwin":
    vm_stat = subprocess.check_output(["vm_stat"], text=True)
    page_size = int(re.search(r"page size of (\d+) bytes", vm_stat).group(1))
    pages = 0
    for name in ("free", "inactive", "speculative", "purgeable"):
        match = re.search(rf"Pages {name}:\s+(\d+)\.", vm_stat)
        pages += int(match.group(1)) if match else 0
    available_kb = pages * page_size // 1024
    try:
        swap = subprocess.check_output(
            ["sysctl", "-n", "vm.swapusage"], text=True, stderr=subprocess.DEVNULL
        )
    except (OSError, subprocess.CalledProcessError):
        swap_total_kb = -1
    else:
        match = re.search(r"total = ([0-9.]+)M", swap)
        swap_total_kb = int(float(match.group(1)) * 1024) if match else -1
else:
    meminfo = {}
    for line in Path("/proc/meminfo").read_text().splitlines():
        key, value = line.split(":", 1)
        meminfo[key] = int(value.split()[0])
    available_kb = meminfo["MemAvailable"]
    swap_total_kb = meminfo["SwapTotal"]
print(physical_kb, available_kb, swap_total_kb)
PY
}

gate_full_rss_start() {
  local sid tracker_pid="" tracker_file="" target scope=session
  sid="$(ps -o sess= -p "$$" 2>/dev/null | tr -d ' ')"
  [ -n "$sid" ] || {
    echo "ERROR gate cannot resolve its session for full-run RSS measurement" >&2
    return 1
  }
  target="$sid"
  if [ "$sid" = 0 ]; then
    scope=tree
    target="$$"
  fi
  read -r GATE_HOST_PHYSICAL_KB GATE_HOST_AVAILABLE_KB GATE_HOST_SWAP_TOTAL_KB \
    < <(gate_host_memory_snapshot)
  GATE_FULL_RSS_STOP_FILE="$(mktemp)"
  gate_rss_track_start "$target" tracker_pid tracker_file \
    "" "$GATE_FULL_RSS_STOP_FILE" "$scope"
  GATE_FULL_RSS_TRACKER_PID="$tracker_pid"
  GATE_FULL_RSS_FILE="$tracker_file"
  GATE_FULL_STARTED_NS="$(gate_monotonic_ns)"
}

gate_full_rss_stop() {  # gate_full_rss_stop <gate-status>
  # The sampler finishes its current session-wide ps sample before it sees the
  # stop file; under host load one sample can take seconds (CORE-0940), so
  # allow 30s by default before calling the sampler hung.
  local status="${1:-0}" metric_status peak_rss_kb elapsed_ns
  local ticks="${GATE_FULL_RSS_STOP_TICKS:-600}"
  local concurrency_cap=1 projected_peak_rss_kb headroom_kb swap_disabled budget_ok
  local dir="${AGENT_EVIDENCE_DIR:-$PWD/.agent-evidence}" record temporary wrote=1 kind
  local run_id="${GATE_RUN_ID:-direct-$$}"
  [ -n "$GATE_FULL_RSS_TRACKER_PID" ] || return 0
  case "$ticks" in ''|*[!0-9]*) ticks=600 ;; esac
  printf 'stop\n' >"$GATE_FULL_RSS_STOP_FILE"
  gate_rss_track_stop "$GATE_FULL_RSS_TRACKER_PID"
  while [ "$ticks" -gt 0 ] && kill -0 "$GATE_FULL_RSS_TRACKER_PID" 2>/dev/null; do
    sleep 0.05
    ticks=$((ticks - 1))
  done
  if kill -0 "$GATE_FULL_RSS_TRACKER_PID" 2>/dev/null; then
    echo "ERROR full-gate RSS sampler did not stop" >&2
    return 1
  fi
  peak_rss_kb="$(gate_rss_read_peak "$GATE_FULL_RSS_FILE")"
  elapsed_ns="$(gate_elapsed_ns "$GATE_FULL_STARTED_NS")"
  projected_peak_rss_kb=$((peak_rss_kb * concurrency_cap))
  headroom_kb=$((GATE_HOST_AVAILABLE_KB - projected_peak_rss_kb))
  case "$GATE_HOST_SWAP_TOTAL_KB" in
    0) swap_disabled=true ;;
    -1) swap_disabled=null ;;
    *) swap_disabled=false ;;
  esac
  [ "$headroom_kb" -ge 0 ] && budget_ok=true || budget_ok=false
  case "$status" in
    0) metric_status=pass ;;
    75) metric_status=abort ;;
    *) metric_status=fail ;;
  esac
  kind="$(gate_evidence_kind)"
  if [ "$kind" = "make-gate" ]; then
    record="$dir/gate-peak-rss.json"
  else
    record="$dir/gate-peak-rss-preflight.json"
  fi
  temporary="$record.partial.$$"
  if mkdir -p "$dir" 2>/dev/null; then
    printf '{"type":"gate_peak_rss","kind":"%s","run_id":"%s","status":"%s","exit_code":%s,"elapsed_s":%s,"elapsed_ns":%s,"peak_rss_kb":%s,"full_gate_concurrency_cap":%s,"projected_peak_rss_kb":%s,"host_physical_memory_kb":%s,"host_available_kb_at_start":%s,"host_swap_total_kb":%s,"swap_disabled":%s,"headroom_kb":%s,"within_available_memory":%s,"timestamp_utc":"%s"}\n' \
      "$kind" "$run_id" "$metric_status" "$status" "$((elapsed_ns / 1000000000))" "$elapsed_ns" "$peak_rss_kb" "$concurrency_cap" \
      "$projected_peak_rss_kb" "$GATE_HOST_PHYSICAL_KB" "$GATE_HOST_AVAILABLE_KB" \
      "$GATE_HOST_SWAP_TOTAL_KB" "$swap_disabled" "$headroom_kb" "$budget_ok" \
      "$(date -u +%Y%m%dT%H%M%SZ)" \
      >"$temporary" 2>/dev/null && mv -f "$temporary" "$record" 2>/dev/null || wrote=0
  else
    wrote=0
  fi
  rm -f "$temporary"
  echo "gate peak_rss_kb=$peak_rss_kb cap=$concurrency_cap headroom_kb=$headroom_kb swap_kb=$GATE_HOST_SWAP_TOTAL_KB"
  rm -f "$GATE_FULL_RSS_FILE" "$GATE_FULL_RSS_FILE.partial" "$GATE_FULL_RSS_STOP_FILE"
  GATE_FULL_RSS_TRACKER_PID=""
  GATE_FULL_RSS_FILE=""
  GATE_FULL_RSS_STOP_FILE=""
  GATE_FULL_STARTED_NS=""
  if [ "$wrote" -eq 0 ] && gate_release_mode; then
    echo "ERROR full-gate peak RSS evidence could not be written" >&2
    return 1
  fi
}

gate_step_is_infrastructure_abort() {  # gate_step_is_infrastructure_abort <status> <log>
  local status="$1" log="$2"
  if [ "$status" -eq 75 ]; then
    grep -Fq 'gate infrastructure aborted' "$log"
    return
  fi
  case "$status" in 130|137|143) ;; *) return 1 ;; esac
  ! grep -Eiq '\b(FAIL|ERROR|panic|not ok|fatal)\b' "$log"
}

gate_record_infrastructure_abort() {  # gate_record_infrastructure_abort <step> <status>
  local step="$1" status="$2" receipt="${GATE_INFRASTRUCTURE_ABORT_FILE:-}"
  [ -n "$receipt" ] || return 0
  printf 'gate infrastructure aborted\nstep=%s\nstatus=%s\n' "$step" "$status" >"$receipt" || return 1
  GATE_ABORT_RECORDED=1
}

# A gate that ends red because another lane failed is not an interrupted gate,
# so it must not leave a receipt that says it was.
gate_withdraw_infrastructure_abort() {
  [ "$GATE_ABORT_RECORDED" -eq 1 ] || return 0
  rm -f "$GATE_INFRASTRUCTURE_ABORT_FILE"
  GATE_ABORT_RECORDED=0
}

# CORE-1815: record a signal that reaches a step's wrapper so run_step can name
# it. The gate never signals a step that is still running (retirement runs only
# after `wait` returns, cleanup only at EXIT), so a record means the sender was
# outside this gate run.
gate_wrapper_signalled() {  # gate_wrapper_signalled <signal>
  [ -n "${GATE_STEP_SIGNAL_FILE:-}" ] || return 0
  printf '%s %s\n' "$1" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >>"$GATE_STEP_SIGNAL_FILE" 2>/dev/null || true
}

# Neither Bash nor Python can read the sender from siginfo on macOS, so name the
# signal and list the processes that commonly send one: other gate
# coordinators, corvint-tasks and fleet reapers. The words are chosen so the
# step log's red-line filter does not pick them up.
gate_report_external_signal() {  # gate_report_external_signal <status> <signal-file>
  local status="$1" file="$2" record
  while IFS= read -r record; do
    printf 'NOTE gate step wrapper received SIG%s at %s; exit status %s\n' \
      "${record%% *}" "${record#* }" "$status"
  done <"$file"
  printf 'NOTE the gate had not signalled this step yet, so the sender is outside this gate run (gate pid %s); sender pid unknown: this host cannot read it from siginfo\n' "$$"
  printf 'NOTE candidate senders at report time (gate coordinators, corvint-tasks, reapers):\n'
  { ps -ax -o pid=,ppid=,pgid=,etime=,command= 2>/dev/null || true; } |
    awk '$5 ~ /(^|\/)(ps|awk|head|sed)$/ { next }
      /gate[.]sh|gate-entry|make gate|corvint-tasks|reap|supervisor|pauser|pkill|killall/' |
    head -n "${GATE_SIGNAL_INVENTORY_LINES:-25}" | sed 's/^/NOTE   /'
}

gate_group_wrapper() {
  local status
  # Exit from a signal trap, rather than from the signal itself, so
  # noninteractive Bash does not print job-control termination notices. The
  # nested command remains in this group for the root cleanup's grace/KILL pass.
  trap 'gate_wrapper_signalled INT; exit 130' INT
  trap 'gate_wrapper_signalled TERM; exit 143' TERM
  set +m
  set +e
  "$@"
  status=$?
  set -e
  trap - INT TERM
  return "$status"
}

# --- step result reuse -------------------------------------------------------
#
# A listed step that already passed on byte-identical inputs is not run again:
# the gate prints `REUSE <step>` and records a `reuse` evidence row naming the
# run that produced the pass. Spec: openspec/specs/gate-step-reuse.
#
# The reuse key covers the step name, its exact command, the gate mode
# (GATE_MODE), the toolchain, the gate-relevant environment and the content
# address of the WHOLE worktree (tracked and untracked files, minus ignored
# ones). Nothing narrower is sound today: Go tests in this repository read
# scripts, docs and fixtures from all over the tree, so any tracked change is
# treated as an input change for every step. Whatever cannot be established
# means the step runs.
#
# Preflight and full gate share passes (CORE-1569). `make gate-preflight` runs
# a subset of this gate's steps, each under the same name and with the same
# command (rule 2 of tools/gate/gate_scope_test.sh). Nothing a step runs reads
# GATE_PREFLIGHT: its readers are the entry prerequisites, the coordinator's
# choice of lock, the evidence label and the dispatch at the bottom of this
# file (tools/gate/gate_step_reuse_test.sh holds that list), so which lane ran
# a step is not an input to it. The key therefore leaves the lane out, along with the
# variables that only say which coordinator lock or machine slot the run
# holds. A step whose preflight variant ever checks less under the same
# command text belongs in gate_step_reuse_mode_bound, which puts the lane back
# in its key.
#
# Never reused: release mode, steps missing from the list below, and a step
# whose inputs changed while it ran. Disable with GATE_STEP_REUSE=0.
#
# Steps both lanes run that stay off the list, and why:
#   - "secret scan (Core + present siblings; best-effort)", "client DRM/EME
#     invariant" and "App Store firewall static gate" read the sibling client
#     checkouts, which no key here covers;
#   - "mutation policy history" reads git history, not only the tree;
#   - every other preflight member took under five seconds in the preflights
#     recorded on 2026-11-14, and a reuse lookup costs about one: listing them
#     would save little, and a miss would pay for both. Some of them also read
#     the host's Docker daemon or the pull request diff.
# Also never listed: anything that reads the network, the clock or host
# performance, and fuzzing, whose value is the fresh run.

# <step> -> the input class its pass is bound to; non-zero = never reused.
#   tree          worktree content, built web bundle and installed web dependencies
#   tree+browser  as tree, plus the Playwright browser directory and inventory
#   tree+base     as tree, plus the diff base and head trees
#   source        worktree content only
#   source+index  worktree content plus what is staged in the index
gate_step_reuse_policy() {
  case "$1" in
    # The Go steps can embed or inspect the web bundle. The web build runs
    # static checks, tsc and Vite, and Vitest uses jsdom. None launches a
    # browser. Only the E2E smoke depends on Playwright's browser inventory.
    "go build"|"linux crossbuild"|"go vet"|\
    "go test -tags beamfall_appstore conformance capabilities graph"|\
    "go test + line-coverage ratchet"|"race-prove"|\
    "web app build"|"web app typecheck + tests")
      printf 'tree\n' ;;
    "web UI E2E smoke (pre-gate)") printf 'tree+browser\n' ;;
    # race-short picks its packages from the diff against the merge base, so the
    # base's content is an input as well.
    "race-short") printf 'tree+base\n' ;;
    # None of these reads the built web bundle, node_modules or a browser, so a
    # preflight on a worktree with no bundle yet shares its pass with the gate
    # that builds one:
    #   - the support, gate-scope and compile-budget selftests build their own
    #     fixture repositories and stub every external command; the only
    #     app-dist and node_modules paths they touch are inside those fixtures;
    #   - golangci-lint reads Go source and its config. internal/web embeds
    #     app-dist, but the pattern is satisfied by tracked placeholder files
    #     and lint never reads embedded content.
    "support script tests"|"golangci-lint (staticcheck + gosec)"|\
    "gate scope selftest"|"compile budget manifest selftest")
      printf 'source\n' ;;
    # These two also ask git what is tracked and staged: the AGPL gate walks
    # `git ls-files`, and the secret-scan selftest scans this checkout's staged
    # blobs, its index-to-worktree diff and its untracked files. Staging or
    # unstaging a path changes their input without changing the worktree.
    "secret scan selftest"|"AGPL forbidden-symbol gate")
      printf 'source+index\n' ;;
    *) return 1 ;;
  esac
}

# <step>: zero when `make gate-preflight` runs a narrower command than `make
# gate` under this step name. Such a step keeps the lane in its key, so a pass
# in one lane is never reused in the other. No step qualifies today.
gate_step_reuse_mode_bound() {
  case "$1" in
    *) return 1 ;;
  esac
}

gate_step_reuse_enabled() {
  [ "${GATE_STEP_REUSE:-1}" = "1" ] || return 1
  ! gate_release_mode
}

gate_step_reuse_dir() {
  local common
  if [ -n "${GATE_STEP_REUSE_DIR:-}" ]; then
    printf '%s\n' "$GATE_STEP_REUSE_DIR"
    return 0
  fi
  # The common git dir is shared by every worktree of this clone and is never
  # tracked, so a pass in a lane worktree is visible to the landing checkout.
  common="$(git rev-parse --git-common-dir 2>/dev/null)" || return 1
  printf '%s/gate-step-reuse\n' "$common"
}

gate_step_reuse_tree() {  # content address of the worktree as it is on disk now
  local index real tree=""
  index="$(mktemp)" || return 1
  real="$(git rev-parse --git-path index 2>/dev/null)" || { rm -f "$index"; return 1; }
  # Start from the real index so unchanged files are not rehashed; the real
  # index itself is never written.
  if [ -f "$real" ]; then
    cp "$real" "$index" 2>/dev/null || { rm -f "$index"; return 1; }
  else
    rm -f "$index"
  fi
  if GIT_INDEX_FILE="$index" git add -A >/dev/null 2>&1; then
    tree="$(GIT_INDEX_FILE="$index" git write-tree 2>/dev/null)" || tree=""
  fi
  rm -f "$index" "$index.lock"
  [ -n "$tree" ] || return 1
  printf '%s\n' "$tree"
}

gate_step_reuse_index() {  # content address of every entry staged in the index
  # Mode, blob, stage and path of each entry, with no stat data, so two
  # worktrees staging the same content agree. Unlike `git write-tree` this
  # reads the index without refreshing it, and it also covers intent-to-add and
  # unmerged entries, which `git ls-files` reports to the steps that walk it.
  local entries
  entries="$(git ls-files --stage -z 2>/dev/null | git hash-object --stdin 2>/dev/null)" || return 1
  [ -n "$entries" ] || return 1
  printf '%s\n' "$entries"
}

gate_step_reuse_dirhash() {  # <dir> -> content hash of an ignored directory, or "absent"
  [ -d "$1" ] || { printf 'absent\n'; return 0; }
  python3 - "$1" <<'PY'
import hashlib, os, sys
root = sys.argv[1]
if not os.path.isdir(root):
    print("absent")
    raise SystemExit(0)
digest = hashlib.sha256()
for base, dirs, files in os.walk(root):
    dirs.sort()
    for name in sorted(files):
        path = os.path.join(base, name)
        digest.update(os.path.relpath(path, root).encode() + b"\0")
        with open(path, "rb") as fh:
            digest.update(hashlib.sha256(fh.read()).digest())
print(digest.hexdigest())
PY
}

gate_step_reuse_max_age() {  # -> GATE_STEP_REUSE_MAX_AGE_S in seconds; non-zero = malformed
  local age="${GATE_STEP_REUSE_MAX_AGE_S:-604800}"
  # Only plain decimal digits: anything else would reach shell arithmetic,
  # where a name aborts the gate under `set -u` and a leading zero means octal.
  case "$age" in ''|*[!0-9]*) return 1 ;; esac
  printf '%s\n' "$((10#$age))"
}

gate_step_reuse_browsers_dir() {  # -> the Playwright browser directory; non-zero = unknown
  # Playwright's registry directory: PLAYWRIGHT_BROWSERS_PATH (or its npm
  # config forms), where 0 means inside the installed package; otherwise the
  # per-OS cache directory. A relative path resolves where the E2E step runs npm.
  local dir="${PLAYWRIGHT_BROWSERS_PATH-${npm_config_playwright_browsers_path-${npm_package_config_playwright_browsers_path-}}}"
  if [ "$dir" = "0" ]; then
    dir="node_modules/playwright-core/.local-browsers"
  elif [ -z "$dir" ]; then
    case "$(uname -s 2>/dev/null)" in
      Darwin) [ -n "${HOME:-}" ] || return 1; dir="$HOME/Library/Caches/ms-playwright" ;;
      Linux)
        dir="${XDG_CACHE_HOME:-}"
        [ -n "$dir" ] || { [ -n "${HOME:-}" ] || return 1; dir="$HOME/.cache"; }
        dir="$dir/ms-playwright" ;;
      *) return 1 ;;
    esac
  fi
  case "$dir" in /*) ;; *) dir="$PWD/internal/web/app/$dir" ;; esac
  printf '%s\n' "$dir"
}

gate_step_reuse_material() {  # <step> <command> <policy> -> everything the key covers
  local name="$1" rerun="$2" policy="$3" tree base="-" head="-" gowork
  local built="-" lock="-" browsers="-" index="-" lane="-"
  # Inputs that live outside the worktree and cannot be content-addressed here
  # make every step run: an external relay vector file, or an active go.work.
  [ -z "${RELAY_VECTORS_PATH:-}" ] || return 1
  gowork="$(go env GOWORK 2>/dev/null)" || return 1
  case "$gowork" in ''|off) ;; *) return 1 ;; esac
  tree="$(gate_step_reuse_tree)" || return 1
  case "$policy" in
    source) ;;
    source+index) index="$(gate_step_reuse_index)" || return 1 ;;
    tree|tree+base|tree+browser)
      if [ "$policy" = "tree+browser" ]; then
        browsers="$(gate_step_reuse_browsers_dir)" || return 1
        browsers="$browsers: $(ls "$browsers" 2>/dev/null | LC_ALL=C sort | tr '\n' ' ')" || return 1
      fi
      if [ "$policy" = "tree+base" ]; then
        # Diff-scoped steps select work from base..head commits, not from the
        # worktree, so both ends are part of the key.
        [ -n "${GATE_DIFF_BASE:-}" ] || return 1
        base="$(git rev-parse --verify "${GATE_DIFF_BASE}^{tree}" 2>/dev/null)" || return 1
        head="$(git rev-parse --verify "${GATE_DIFF_HEAD:-HEAD}^{tree}" 2>/dev/null)" || return 1
      fi
      # The built web bundle is ignored by git but embedded by the Go build, so
      # a checkout with a missing or different bundle never shares a pass.
      built="$(gate_step_reuse_dirhash internal/web/app-dist/production 2>/dev/null)" || return 1
      [ -n "$built" ] || return 1
      lock="absent"
      if [ -f internal/web/app/node_modules/.package-lock.json ]; then
        lock="$(git hash-object internal/web/app/node_modules/.package-lock.json 2>/dev/null)" || return 1
      fi ;;
    *) return 1 ;;
  esac
  if gate_step_reuse_mode_bound "$name"; then
    lane="$(gate_evidence_kind)"
  fi
  printf 'gate-step-reuse/2\nstep=%s\ncommand=%s\nmode=%s\nlane=%s\ntree=%s\nindex=%s\nbase=%s\nhead=%s\n' \
    "$name" "$rerun" "${GATE_MODE:-}" "$lane" "$tree" "$index" "$base" "$head"
  printf 'built=%s\n' "$built"
  printf 'node_modules=%s\n' "$lock"
  printf 'npm=%s\n' "$(npm --version 2>/dev/null)"
  printf 'browsers=%s\n' "$browsers"
  printf 'ffmpeg=%s %s\n' "$(command -v ffmpeg 2>/dev/null)" "$(ffmpeg -version 2>/dev/null | head -n 1)"
  printf 'ffprobe=%s %s\n' "$(command -v ffprobe 2>/dev/null)" "$(ffprobe -version 2>/dev/null | head -n 1)"
  printf 'host=%s\n' "$(uname -sm 2>/dev/null)"
  printf 'go=%s\n' "$(go version 2>/dev/null)"
  printf 'goenv=%s\n' "$(go env GOOS GOARCH CGO_ENABLED GOFLAGS GOEXPERIMENT 2>/dev/null | tr '\n' ' ')"
  printf 'node=%s\n' "$(node --version 2>/dev/null)"
  printf 'golangci-lint=%s\n' "$(golangci-lint version 2>/dev/null | head -n 1)"
  printf 'python=%s\n' "$(python3 --version 2>&1)"
  printf 'bash=%s\n' "$(bash --version 2>/dev/null | head -n 1)"
  printf 'git=%s\n' "$(git --version 2>/dev/null)"
  # Per-run bookkeeping is excluded; an unknown variable only ever costs a miss.
  # So are the lane (GATE_PREFLIGHT, keyed above for a mode-bound step) and the
  # variables that say which coordinator lock or machine slot the run holds.
  { env | LC_ALL=C grep -E '^(GO[A-Z0-9_]*|CGO_[A-Z0-9_]*|BEAMFALL_[A-Z0-9_]*|GATE_[A-Z0-9_]*|NODE_[A-Z0-9_]*|PLAYWRIGHT_[A-Z0-9_]*|CI)=' |
    LC_ALL=C grep -Ev '^(GATE_RUN_ID|GATE_PROCESS_[A-Z0-9_]*|GATE_DIFF_(BASE|HEAD)|GATE_LANE_DIR|GATE_LOG_TAIL|GATE_STEP_REUSE[A-Z0-9_]*|GATE_PREFLIGHT|BEAMFALL_GATE_CAPACITY_(FD|HELD)|BEAMFALL_GATE_SLOT_[A-Z0-9_]*)=' |
    LC_ALL=C sort; } || true
}

gate_step_reuse_key() {  # stdin: material -> sha256
  python3 -c 'import hashlib, sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())'
}

gate_step_reuse_lookup() {  # <record> <key> -> "run=<id> kind=<lane> age_s=<n> saved_s=<n>"; non-zero = run the step
  local max_age
  [ -f "$1" ] || return 1
  max_age="$(gate_step_reuse_max_age)" || return 1
  python3 - "$1" "$2" "$max_age" <<'PY'
import sys
import time

path, key, max_age = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    max_age = int(max_age)
    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    if not lines or lines[0] != "gate-step-reuse-record/2":
        raise ValueError("format")
    fields = dict(line.split("=", 1) for line in lines[1:] if "=" in line)
    if fields["key"] != key or fields["status"] != "pass":
        raise ValueError("key")
    age = int(time.time()) - int(fields["passed_at"])
    if age < 0 or age > max_age:
        raise ValueError("age")
    saved = int(fields["elapsed_ns"]) // 1_000_000_000
    run_id = fields["run_id"]
    kind = fields["kind"]
    for value in (run_id, kind):
        if not value or any(c.isspace() for c in value):
            raise ValueError("run")
except Exception:
    sys.exit(1)
print(f"run={run_id} kind={kind} age_s={age} saved_s={saved}")
PY
}

gate_step_reuse_record() {  # <step> <command> <policy> <material before the step> <elapsed_ns> <key before the step>
  local name="$1" rerun="$2" policy="$3" before="$4" elapsed_ns="$5" key="$6" dir material tmp max_age
  dir="$(gate_step_reuse_dir)" || return 0
  if ! max_age="$(gate_step_reuse_max_age)"; then
    echo "NOREUSE $name (GATE_STEP_REUSE_MAX_AGE_S is not a whole number of seconds; pass not recorded for reuse)"
    return 0
  fi
  # The pass only proves the inputs it started from. If they moved while the
  # step ran, there is no single input state to bind the pass to. The built
  # web bundle is the one output a step may write: the pass is recorded
  # against the bundle the step left behind, so a later run reuses it only
  # while that same bundle is still in place.
  material="$(gate_step_reuse_material "$name" "$rerun" "$policy")" || return 0
  # Only byte-identical snapshots already have the final key. A bundle
  # change still needs both the non-output comparison and a fresh digest.
  if [ "$material" != "$before" ]; then
    if [ "$(printf '%s\n' "$material" | grep -v '^built=')" != "$(printf '%s\n' "$before" | grep -v '^built=')" ]; then
      echo "NOREUSE $name (inputs changed while the step ran; pass not recorded for reuse): $(
        diff <(printf '%s\n' "$before") <(printf '%s\n' "$material") | sed -n 's/^> \([^=]*\)=.*/\1/p' |
          grep -v '^built$' | LC_ALL=C sort -u | tr '\n' ' ')"
      return 0
    fi
    key="$(printf '%s\n' "$material" | gate_step_reuse_key)" || return 0
  fi
  [ -d "$dir" ] || mkdir -p "$dir" 2>/dev/null || return 0
  find "$dir" -type f -mtime +"$(( (max_age + 86399) / 86400 ))" -delete 2>/dev/null || true
  tmp="$(mktemp "$dir/.tmp.XXXXXX" 2>/dev/null)" || return 0
  {
    # kind names the lane that produced the pass, so a reuse line and its
    # evidence row say whether a gate is standing on a preflight's result.
    printf 'gate-step-reuse-record/2\nkey=%s\nstatus=pass\npassed_at=%s\nelapsed_ns=%s\nrun_id=%s\nkind=%s\n\n' \
      "$key" "$(date +%s)" "$elapsed_ns" "${GATE_RUN_ID:-direct-$$}" "$(gate_evidence_kind)"
    printf '%s\n' "$material"
  } >"$tmp" 2>/dev/null && mv -f "$tmp" "$dir/$key" 2>/dev/null || rm -f "$tmp"
  return 0
}

# A step has three parts: begin, launch and finish. run_step does them in turn; a
# parallel step does other work between launch and finish. All three run in the
# gate's own shell, which therefore owns every step's process group, reads its
# exit status, and is the only writer to the gate's output. They share the
# caller's locals, named here so that a parallel step can keep them meanwhile.
GATE_STEP_STATE="name log rerun start reuse_policy reuse_material reuse_key signal_file command_pid rss_tracker_pid rss_tracker_file"

# Sets reused=1 when an earlier pass stands in for the step.
gate_step_begin() {  # gate_step_begin <name> <command...>
  local reuse_dir="" reuse_hit=""
  name="$1"
  shift
  rerun="$(format_command "$@")"
  if gate_step_reuse_enabled && reuse_policy="$(gate_step_reuse_policy "$name")" &&
    reuse_dir="$(gate_step_reuse_dir)" &&
    reuse_material="$(gate_step_reuse_material "$name" "$rerun" "$reuse_policy")" &&
    reuse_key="$(printf '%s\n' "$reuse_material" | gate_step_reuse_key)"; then
    if reuse_hit="$(gate_step_reuse_lookup "$reuse_dir/$reuse_key" "$reuse_key")"; then
      gate_metric "$name" reuse 0 0 "$rerun [$reuse_hit key=$reuse_key]"
      echo "REUSE $name ($reuse_hit)"
      reused=1
      return 0
    fi
  else
    reuse_key=""
  fi
  log="$(mktemp)"
  start="$(gate_monotonic_ns)"
  gate_metric "$name" running 0 0 "$rerun"
  echo "RUN $name"
}

# Runs the command in a process group of its own, registered for the EXIT/TERM
# cleanup trap, with all its output in the step's log.
gate_step_launch() {  # gate_step_launch <owner> <command...>
  local owner="$1" step_pgid="" pgid_tries
  shift
  signal_file="$(mktemp)"
  set -m
  (
    export GATE_PROCESS_GROUP_OWNED=1
    export GATE_STEP_SIGNAL_FILE="$signal_file"
    gate_group_wrapper "$@"
  ) >"$log" 2>&1 &
  command_pid=$!
  gate_register_group "$command_pid" "$owner"
  set +m
  # The step's process group id is its own leader pid (see
  # gate_rss_sample_kb); ask the OS rather than assume, since a freshly
  # backgrounded pid can take a beat to show up in `ps`.
  pgid_tries=10
  while [ "$pgid_tries" -gt 0 ]; do
    step_pgid="$(ps -o pgid= -p "$command_pid" 2>/dev/null | tr -d ' ')" || step_pgid=""
    [ -n "$step_pgid" ] && break
    pgid_tries=$((pgid_tries - 1))
    sleep 0.05
  done
  [ -z "$step_pgid" ] || gate_rss_track_start "$step_pgid" rss_tracker_pid rss_tracker_file
}

run_step() {
  local name="" log="" rerun="" start="" reuse_policy="" reuse_material="" reuse_key=""
  local signal_file="" command_pid="" rss_tracker_pid="" rss_tracker_file=""
  local reused=0 aborted=0 status=0
  gate_step_begin "$@"
  [ "$reused" -eq 0 ] || return 0
  shift
  set +e
  # Keep even logically foreground work visible to the EXIT/TERM cleanup trap.
  # A root invocation creates an owned group; a nested invocation (notably the
  # two slow-orchestration lanes) stays in its wrapper's existing owned group.
  if [ "${GATE_PROCESS_GROUP_OWNED:-0}" = "1" ]; then
    "$@" >"$log" 2>&1
    status=$?
  else
    gate_step_launch "step:$name" "$@"
  fi
  gate_step_finish
}

# Waits for the command, then records and prints the verdict. Returns the
# step's status, or 75 with aborted=1 when the step was interrupted. A verdict
# that cannot be recorded or printed is a failure. Each such command says so
# itself: errexit is off in here whenever a caller tests the result, as every
# parallel step's does.
gate_step_finish() {
  local retire_status=0 externally_signalled=0 step_members="" peak_rss_kb=0
  local elapsed_ns elapsed_s failure_dir failure_log slug unrecorded=""
  set +e
  if [ -n "$command_pid" ]; then
    wait "$command_pid" 2>/dev/null
    status=$?
    # Read the record before retiring: retirement sends its own TERM.
    if [ -s "$signal_file" ] && [ "$status" -gt 128 ]; then
      externally_signalled=1
      gate_report_external_signal "$status" "$signal_file" >>"$log"
    fi
    rm -f "$signal_file"
    gate_group_alive "$command_pid" && step_members="$(gate_group_members "$command_pid" "$(gate_group_owner "$command_pid")")"
    gate_retire_group "$command_pid" || retire_status=$?
    if [ "$retire_status" -ne 0 ]; then
      printf 'ERROR gate step left a residual process group: pgid=%s cleanup_status=%s\n' \
        "$command_pid" "$retire_status" >>"$log"
      [ -z "$step_members" ] || printf '%s\n' "$step_members" >>"$log"
      [ "$status" -ne 0 ] || status=1
    fi
  fi
  if [ -n "$rss_tracker_pid" ]; then
    gate_rss_track_stop "$rss_tracker_pid"
    peak_rss_kb="$(gate_rss_read_peak "$rss_tracker_file")"
    rm -f "$rss_tracker_file" "$rss_tracker_file.partial"
  fi
  set -e
  elapsed_ns="$(gate_elapsed_ns "$start")" || { elapsed_ns=0; unrecorded="elapsed time"; }
  elapsed_s="$((elapsed_ns / 1000000000))"
  # An externally signalled step is an interrupted run, not a red one, even
  # when the signal also left a residual group for retirement to reap.
  if [ "$externally_signalled" -eq 1 ] || gate_step_is_infrastructure_abort "$status" "$log"; then
    gate_metric "$name" abort "$status" "$elapsed_ns" "$rerun" "$peak_rss_kb" || unrecorded="evidence row"
    {
      echo "gate infrastructure aborted: step=$name status=$status" &&
        echo "rerun: $rerun" &&
        tail -n "${GATE_LOG_TAIL:-200}" "$log"
    } >&2 || unrecorded="output"
    [ -n "$unrecorded" ] || gate_record_infrastructure_abort "$name" "$status" || unrecorded="abort receipt"
    rm -f "$log"
    if [ -n "$unrecorded" ]; then
      echo "ERROR gate step $name: could not record its $unrecorded" >&2
      return 1
    fi
    aborted=1
    return 75
  fi
  gate_metric "$name" "$([[ "$status" -eq 0 ]] && echo pass || echo fail)" "$status" "$elapsed_ns" "$rerun" "$peak_rss_kb" \
    || unrecorded="evidence row"
  if [ -n "$unrecorded" ]; then
    echo "ERROR gate step $name: could not record its $unrecorded" >&2
    [ "$status" -ne 0 ] || status=1
  fi
  if [[ "$status" -eq 0 ]]; then
    echo "PASS $name elapsed_s=$elapsed_s" || return 1
    rm -f "$log" || return 1
    if [ -n "$reuse_key" ]; then
      gate_step_reuse_record "$name" "$rerun" "$reuse_policy" "$reuse_material" "$elapsed_ns" "$reuse_key" || return 1
    fi
    return 0
  fi
  echo "FAIL $name elapsed_s=$elapsed_s" >&2
  echo "rerun: $rerun" >&2
  if ! grep -Ei '\b(FAIL|ERROR|panic|not ok|fatal)\b' "$log" | tail -n "${GATE_LOG_TAIL:-200}" >&2; then
    tail -n "${GATE_LOG_TAIL:-200}" "$log" >&2
  fi
  {
    printf '\n[gate failure metadata]\n'
    printf 'step=%s\nstatus=%s\nrerun=%s\n' "$name" "$status" "$rerun"
  } >>"$log"
  failure_dir="${AGENT_EVIDENCE_DIR:-$PWD/.agent-evidence}/gate-failures"
  slug="$(printf '%s' "$name" | tr -cs 'A-Za-z0-9._-' '-')"
  slug="${slug%-}"
  failure_log=""
  if mkdir -p "$failure_dir" 2>/dev/null; then
    failure_log="$(mktemp "$failure_dir/$(date -u +%Y%m%dT%H%M%SZ)-${slug:-step}-${BASHPID:-$$}.XXXXXX" 2>/dev/null || true)"
  fi
  if [ -n "$failure_log" ] && cp "$log" "$failure_log" 2>/dev/null; then
    echo "full log: $failure_log" >&2
    rm -f "$log"
  else
    [ -z "$failure_log" ] || rm -f "$failure_log"
    echo "full log (temporary fallback): $log" >&2
  fi
  return "$status"
}

# Starts a step and leaves it running. Sets <pid_variable> for wait_parallel.
start_parallel_step() {  # start_parallel_step <pid_variable> <name> <command...>
  local pid_variable="$1" field
  local name="" log="" rerun="" start="" reuse_policy="" reuse_material="" reuse_key=""
  local signal_file="" command_pid="" rss_tracker_pid="" rss_tracker_file="" reused=0
  shift
  gate_step_begin "$@"
  if [ "$reused" -eq 1 ]; then
    printf -v "$pid_variable" '%s' reused
    return 0
  fi
  shift
  gate_step_launch "parallel:$pid_variable" "$@"
  for field in $GATE_STEP_STATE; do
    printf -v "GATE_PARALLEL_${command_pid}_$field" '%s' "${!field}"
  done
  unset "GATE_PARALLEL_${command_pid}_result"
  GATE_PARALLEL_RUNNING="$GATE_PARALLEL_RUNNING $command_pid"
  printf -v "$pid_variable" '%s' "$command_pid"
}

# Finishes a parallel step whose wrapper has ended and keeps its result: 0
# passed, 75 interrupted, 1 failed.
gate_finish_parallel_step() {  # gate_finish_parallel_step <pid>
  local pid="$1" field saved held kept="" result=0 aborted=0 status=0
  # Named by GATE_STEP_STATE.
  local name log rerun start reuse_policy reuse_material reuse_key
  local signal_file command_pid rss_tracker_pid rss_tracker_file
  for field in $GATE_STEP_STATE; do
    saved="GATE_PARALLEL_${pid}_$field"
    printf -v "$field" '%s' "${!saved}"
    unset "$saved"
  done
  gate_step_finish || result=1
  if [ "$aborted" -eq 1 ]; then
    result=75
  elif [ "$result" -ne 0 ]; then
    GATE_PARALLEL_FAILED=1
  fi
  printf -v "GATE_PARALLEL_${pid}_result" '%s' "$result"
  for held in $GATE_PARALLEL_RUNNING; do
    [ "$held" = "$pid" ] || kept="$kept $held"
  done
  GATE_PARALLEL_RUNNING="$kept"
}

gate_parallel_running() {  # gate_parallel_running <pid>
  local held
  for held in $GATE_PARALLEL_RUNNING; do [ "$held" = "$1" ] && return 0; done
  return 1
}

gate_parallel_result() {  # gate_parallel_result <pid>: a step without a result counts as failed
  local result_variable="GATE_PARALLEL_$1_result"
  if [ "$1" = reused ]; then printf 0; else printf '%s' "${!result_variable:-1}"; fi
}

# Returns 0 when every named step passed, 75 when the only trouble is an
# interruption, 1 otherwise. While it waits it reports any parallel step that
# ends, so an early result is printed and timed when it happens.
wait_parallel() {  # wait_parallel <pid...>
  local status=0 pid other ended
  for pid in "$@"; do
    while gate_parallel_running "$pid"; do
      ended=0
      for other in $GATE_PARALLEL_RUNNING; do
        kill -0 "$other" 2>/dev/null && continue
        gate_finish_parallel_step "$other"
        ended=1
      done
      [ "$ended" -eq 1 ] || sleep 0.2
    done
    case "$(gate_parallel_result "$pid")" in
      0) ;;
      75) [ "$status" -ne 0 ] || status=75 ;;
      *) status=1 ;;
    esac
  done
  # An interruption never hides a failure, even one in a step nobody waited for.
  [ "$status" -ne 75 ] || [ "$GATE_PARALLEL_FAILED" -eq 0 ] || status=1
  [ "$status" -ne 1 ] || gate_withdraw_infrastructure_abort
  return "$status"
}

run_support_orchestration_tests() {
  (
    unset GATE_PREFLIGHT
    # Keep coordinator fixtures serial. Stagger the two internally parallel
    # reuse and host suites, then leave short jobs to fill the last gaps.
    python3 tools/gate/support_tests_test.py &&
    python3 tools/gate/support_tests.py \
      --coordinator \
        'python3 tools/gate/gate_latest_test.py' \
        'python3 script/gate_capacity_test.py' \
        'python3 script/gate_slot_test.py' \
        'tools/gate/gate_cleanup_test.sh' \
        'tools/gate/gate_rerun_test.sh' \
      --independent \
        'tools/gate/gate_step_reuse_test.sh' \
        'script/nightly-freshness_test.sh' \
        'script/gate_host_test.sh' \
        'python3 script/check_contract_registry_test.py' \
        'script/crossrepo-conformance_pin_test.sh' \
        'tools/gate/race_short_cache_test.sh' \
        'script/ui_catalog_test.sh' \
        'script/client-drm-eme-check_test.sh' \
        'script/compat-matrix-check_test.sh' \
        'script/release-gate-evidence_test.sh' \
        'script/clean-checkout-canary_test.sh' \
        'tools/gate/race_prove_test.sh' \
        'tools/gate/gate_go_lanes_test.sh' \
        'script/gate-affected_test.sh' \
        'python3 script/gate_disk_space_test.py' \
        'tools/gate/web_runner_test.sh' \
        'script/check-quarantine_test.sh' \
        'script/l10n-add-locale_test.sh' \
        'python3 script/source_artifact_test.py' \
        'script/release-workflow-test.sh' \
        'tools/gate/design-token-drift_test.sh' \
        'python3 script/test_read_scopes_test.py' \
        'python3 script/test_commands_test.py'
  )
}

run_gate_scope_selftest() {
  (
    unset GATE_PREFLIGHT
    tools/gate/gate_scope_test.sh
  )
}

# --- coverage and race lanes on a large host --------------------------------
#
# CORE-0980: the coverage step and race-short are the two longest steps and
# leave most of a large host idle when they run one after the other. On a host
# with room for both they run at the same time; every other host keeps the
# serial order. The gate's environment allowlist drops custom variables, so the
# choice comes from the host itself, and anything unreadable means serial.
#
# CPUs: race-short runs at most 4 packages x 2 parallel tests, so 24 leaves
# coverage 16, more than the whole 12-core Mac that runs these steps in turn.
# Memory: a whole passing Linux gate peaked at 6.7 GB RSS (gate-peak-rss.json,
# 2026-12-23). Two of those is 13.3 GB; half as much again is 20 GiB.
GATE_GO_LANES=serial
GATE_GO_LANES_MIN_CPUS=24
GATE_GO_LANES_MIN_AVAILABLE_KB=$((20 * 1024 * 1024))

gate_host_capacity() {  # -> "<cpus> <available-kb>" usable by this process; non-zero = unknown
  local memory
  memory="$(gate_host_memory_snapshot)" || return 1
  python3 - "$memory" <<'PY'
import os
from pathlib import Path
import sys

available_kb = int(sys.argv[1].split()[1])
if sys.platform == "linux":
    cpus = len(os.sched_getaffinity(0))
    # A container's limits bind before the host's totals do. Every level from
    # this process's cgroup up to the mount can hold one. Without cgroup v2 a
    # limit could go unseen, so that is an unknown host.
    top = Path("/sys/fs/cgroup")
    if not (top / "cgroup.controllers").is_file():
        raise SystemExit("cgroup v2 is not mounted")
    path = next(line[3:] for line in Path("/proc/self/cgroup").read_text().splitlines()
                if line.startswith("0::"))
    level = top / path.lstrip("/")
    if ".." in level.parts or not level.is_dir():
        raise SystemExit("own cgroup is not visible")
    while True:
        if (level / "cpu.max").is_file():
            quota, period = (level / "cpu.max").read_text().split()
            if quota != "max":
                cpus = min(cpus, int(quota) // int(period))
        if (level / "memory.max").is_file():
            limit = (level / "memory.max").read_text().strip()
            if limit != "max":
                stat = dict(line.split() for line in (level / "memory.stat").read_text().splitlines())
                used = int((level / "memory.current").read_text()) - int(stat["inactive_file"])
                available_kb = min(available_kb, max(0, int(limit) - used) // 1024)
        if level == top:
            break
        level = level.parent
else:
    cpus = os.cpu_count() or 0
print(cpus, available_kb)
PY
}

# Zero when race-short may run the full suite of a heavy package, or when that
# cannot be ruled out. Those shards already fill a 32-core host, and beside them
# cmd/beamfall has hit its 1800 s race deadline (CORE-4955).
gate_race_short_may_promote() (
  configure_race_short_scope
  # No usable diff means the full-tree scope, which promotes nothing.
  [ -n "${GATE_DIFF_BASE:-}" ] || exit 1
  packages="$(sed -nE '/^RACE_SHORT_(EXCLUDED|HOT)_PKGS=\(/,/^\)/s#^ *github.com/beamfall/core/##p' script/race-test.sh)" || exit 0
  [ -n "$packages" ] || exit 0
  paths="$(git diff --no-renames --name-only "$GATE_DIFF_BASE" "${GATE_DIFF_HEAD:-HEAD}" 2>/dev/null)" || exit 0
  while IFS= read -r path; do
    case "$path" in *.go) ;; *) continue ;; esac
    while IFS= read -r package; do
      [ "${path%/*}" != "$package" ] || exit 0
    done <<<"$packages"
  done <<<"$paths"
  exit 1
)

gate_choose_go_lanes() {  # sets GATE_GO_LANES to overlap or serial and says why
  local capacity cpus="" available_kb=""
  GATE_GO_LANES=serial
  capacity="$(gate_host_capacity 2>/dev/null)" || capacity=""
  read -r cpus available_kb _ <<<"$capacity" || true
  case "$cpus" in ''|*[!0-9]*) available_kb="" ;; esac
  case "$available_kb" in
    ''|*[!0-9]*)
      echo "GO LANES serial: host CPU count and available memory could not be read"
      return 0 ;;
  esac
  local seen="$cpus CPUs, $((available_kb / 1024)) MiB available"
  local need="$GATE_GO_LANES_MIN_CPUS CPUs and $((GATE_GO_LANES_MIN_AVAILABLE_KB / 1024)) MiB"
  if [ "$cpus" -lt "$GATE_GO_LANES_MIN_CPUS" ] || [ "$available_kb" -lt "$GATE_GO_LANES_MIN_AVAILABLE_KB" ]; then
    echo "GO LANES serial: host has $seen; overlapping coverage and race-short needs $need"
  elif gate_race_short_may_promote; then
    echo "GO LANES serial: host has $seen, but race-short may run the full suite of a changed heavy package"
  else
    GATE_GO_LANES=overlap
    echo "GO LANES overlap: coverage runs beside race-prove and race-short; host has $seen (needs $need)"
  fi
}

# Runs coverage beside race-prove then race-short. Both lanes always finish and
# both results are printed; a failure in either fails the gate. race-short still
# starts only after race-prove shows that the detector is live.
run_overlapped_go_lanes() {
  local pid_line_coverage pid_race_prove pid_race_short
  local status=0 coverage_status=0 prove_result race_result
  start_parallel_step pid_line_coverage "go test + line-coverage ratchet" go run ./cmd/covratchet -floor testing/coverage-floor.json
  start_parallel_step pid_race_prove "race-prove" make race-prove
  if wait_parallel "$pid_race_prove"; then
    prove_result="$(gate_lane_result "$pid_race_prove")"
    # After coverage has started, so its environment matches the serial order.
    configure_race_short_scope
    start_parallel_step pid_race_short "race-short" make race-short
    wait_parallel "$pid_line_coverage" "$pid_race_short" || status=$?
    race_result="$(gate_lane_result "$pid_race_short")"
  else
    status=$?
    prove_result="$(gate_lane_result "$pid_race_prove")"
    race_result="not run (race-prove $prove_result)"
    wait_parallel "$pid_line_coverage" || coverage_status=$?
    # race-prove was interrupted (75) or failed (1); a failed coverage makes it 1.
    [ "$coverage_status" -ne 1 ] || status=1
  fi
  echo "GO LANES results: coverage $(gate_lane_result "$pid_line_coverage"); race-prove $prove_result; race-short $race_result"
  return "$status"
}

gate_lane_result() {  # gate_lane_result <pid>
  case "$(gate_parallel_result "$1")" in
    0) printf passed ;;
    75) printf aborted ;;
    *) printf failed ;;
  esac
}

# --- overlapped script-scoped lanes ----------------------------------------
#
# The two script-scoped orchestration lanes are latency-bound, not CPU-bound:
# they drove the roadmap dispatcher (retired by ADR-0227; these helpers now
# have no call site) through hundreds of fixture invocations plus
# barrier waits on a single thread. Measured 2026-07-25 on this host, the "slow
# orchestration" step is ~730-870s and roughly half of that is subprocess
# turnaround. Everything else in the gate is CPU-bound Go work. Running the two
# profiles back to back therefore charges the gate their full wall clock on a
# machine that is idle in exactly the dimension they need.
#
# These helpers start those lanes ahead of the gate's serial tail (see the
# prestart_lane call site for why that point and not the top of the gate) so the
# two profiles overlap. Nothing about WHAT runs changes: the same commands run
# once, in the same order, and the run_scoped_step calls further down still own
# the pass/fail verdict, the evidence row and the failure-log capture — they
# join a lane that is already running instead of starting one. When the scope
# check says the lane does not apply, nothing is prestarted and the join falls
# back to running the command inline, so the step is correct either way.

GATE_LANE_DIR=""

prestart_lane() {  # prestart_lane <slot> <command...>
  local slot="$1" pid rss_tracker_pid rss_tracker_file
  shift
  [ -n "$GATE_LANE_DIR" ] || GATE_LANE_DIR="$(mktemp -d)"
  # Same ownership shape as start_parallel_step: the wrapper subshell leads the
  # process group so the root EXIT/TERM cleanup can reap the whole tree if an
  # earlier step reds the gate while the lane is still running.
  set -m
  (
    export GATE_PROCESS_GROUP_OWNED=1
    lane_status=0
    gate_group_wrapper "$@" >"$GATE_LANE_DIR/$slot.log" 2>&1 || lane_status=$?
    printf '%s' "$lane_status" >"$GATE_LANE_DIR/$slot.status.partial"
    mv "$GATE_LANE_DIR/$slot.status.partial" "$GATE_LANE_DIR/$slot.status"
  ) &
  pid=$!
  set +m
  printf '%s' "$pid" >"$GATE_LANE_DIR/$slot.pid"
  gate_monotonic_ns >"$GATE_LANE_DIR/$slot.start"
  gate_register_group "$pid" "lane:$slot"
  # The lane's own pid is its pgid (same `set -m` fork shape as run_step and
  # start_parallel_step), so it is RSS-sampled the same way run_step samples
  # its own command. join_lane runs in a different process (it is itself a
  # run_step command), so the peak is handed off through a file at a known
  # path instead of a shell variable.
  gate_rss_track_start "$pid" rss_tracker_pid rss_tracker_file "$GATE_LANE_DIR/$slot.rss_peak"
  printf '%s' "$rss_tracker_pid" >"$GATE_LANE_DIR/$slot.rss_tracker_pid"
  echo "PRESTART $slot"
}

# Runs as the step body, i.e. inside run_step's own child process. A child
# cannot `wait` on its parent's other children, so the lane's completion is
# observed through its process group and its verdict is read from the status
# file the lane writes last. A lane that dies without writing one fails closed.
join_lane() {  # join_lane <slot> <fallback-command...>
  local slot="$1" pid status wall_ns wall_s peak_rss_kb=0
  shift
  [ -n "$GATE_LANE_DIR" ] && [ -f "$GATE_LANE_DIR/$slot.pid" ] || { "$@"; return $?; }
  pid="$(cat "$GATE_LANE_DIR/$slot.pid")"
  while gate_group_alive "$pid"; do sleep 0.2; done
  # Give the lane's own RSS sampler (same 0.2s cadence, prestart_lane) one more
  # tick to land its atomic rename of the final peak before this reads it.
  sleep 0.3
  wall_ns="$(gate_elapsed_ns "$(cat "$GATE_LANE_DIR/$slot.start")")"
  wall_s="$((wall_ns / 1000000000))"
  cat "$GATE_LANE_DIR/$slot.log" 2>/dev/null || true
  if [ ! -f "$GATE_LANE_DIR/$slot.status" ]; then
    echo "gate infrastructure aborted: overlapped lane $slot exited without recording a verdict" >&2
    return 75
  fi
  status="$(cat "$GATE_LANE_DIR/$slot.status")"
  peak_rss_kb="$(cat "$GATE_LANE_DIR/$slot.rss_peak" 2>/dev/null)"
  case "$peak_rss_kb" in ''|*[!0-9]*) peak_rss_kb=0 ;; esac
  # The run_step row above this measures only the join, so record the lane's own
  # wall clock too: the per-step profile is what this gate is tuned against.
  gate_metric "$slot orchestration lane (overlapped)" \
    "$([ "$status" -eq 0 ] && echo pass || echo fail)" "$status" "$wall_ns" "overlap:$slot" "$peak_rss_kb"
  echo "overlapped lane $slot wall_s=$wall_s peak_rss_kb=$peak_rss_kb"
  return "$status"
}

# The lane is drained by the time join_lane returns; retiring it here (in the
# shell that owns the group list) keeps gate_cleanup_children from reporting a
# residual process group on an otherwise green exit.
retire_lane() {  # retire_lane <slot>
  local slot="$1" pid retire_status=0 rss_tracker_pid
  [ -n "$GATE_LANE_DIR" ] && [ -f "$GATE_LANE_DIR/$slot.pid" ] || return 0
  pid="$(cat "$GATE_LANE_DIR/$slot.pid")"
  if gate_group_is_registered "$pid"; then
    gate_retire_group "$pid" || retire_status=$?
  fi
  # The RSS sampler is this shell's own background job (prestart_lane forked it
  # here, not inside the lane's group), so it is reaped the same way run_step
  # reaps its own tracker: wait for its natural exit, never kill -> no bogus
  # "Terminated" notice, and no zombie left for gate_cleanup_children to flag
  # as a residual process group.
  if [ -f "$GATE_LANE_DIR/$slot.rss_tracker_pid" ]; then
    rss_tracker_pid="$(cat "$GATE_LANE_DIR/$slot.rss_tracker_pid" 2>/dev/null)"
    [ -n "$rss_tracker_pid" ] && gate_rss_track_stop "$rss_tracker_pid"
  fi
  # The lane's handoff files are scratch, and a gate that leaked one mktemp dir
  # per run would quietly fill TMPDIR on a host that runs this gate all day.
  rm -f "$GATE_LANE_DIR/$slot.pid" "$GATE_LANE_DIR/$slot.start" \
    "$GATE_LANE_DIR/$slot.status" "$GATE_LANE_DIR/$slot.log" \
    "$GATE_LANE_DIR/$slot.rss_peak" "$GATE_LANE_DIR/$slot.rss_peak.partial" \
    "$GATE_LANE_DIR/$slot.rss_tracker_pid"
  rmdir "$GATE_LANE_DIR" 2>/dev/null || true
  if [ "$retire_status" -eq 1 ]; then
    echo "ERROR overlapped lane $slot left a residual process group: pgid=$pid" >&2
    return 1
  fi
  return 0
}

# CORE-0979: a local main that is merely behind origin/main (nobody pulled the
# shared checkout) made a lane cut from origin/main diff against the stale tip,
# pulling main's own commits (go.mod, tools/gate) into the lane's scope and
# forcing the full race tier. Prefer origin/main only when local main is its
# ancestor; a local main that is ahead or diverged keeps today's behaviour.
gate_main_ref() {
  if git rev-parse --verify --quiet 'refs/remotes/origin/main^{commit}' >/dev/null 2>&1 &&
    git merge-base --is-ancestor 'refs/heads/main' 'refs/remotes/origin/main' 2>/dev/null; then
    printf '%s\n' 'refs/remotes/origin/main'
  else
    printf '%s\n' 'refs/heads/main'
  fi
}

changed_paths() {
  local base="${GATE_BASE_SHA:-}" head="${GATE_HEAD_SHA:-}" base_sha head_sha merge_base_sha
  local committed staged unstaged
  if [ -n "$base$head" ]; then
    [ -n "$base" ] && [ -n "$head" ] || return 1
    base_sha="$(git rev-parse --verify "$base^{commit}" 2>/dev/null)" || return 1
    head_sha="$(git rev-parse --verify "$head^{commit}" 2>/dev/null)" || return 1
    git merge-base --is-ancestor "$base_sha" "$head_sha" 2>/dev/null || return 1
    git diff --name-only "$base_sha" "$head_sha" || return 1
    return 0
  fi
  staged="$(git diff --name-only --cached 2>/dev/null)" || return 1
  unstaged="$(git diff --name-only 2>/dev/null)" || return 1
  # Local scope is the union of committed branch changes and tracked dirt. Diff
  # branch commits from the merge base so a dirty worktree cannot hide them.
  # Untracked-only trees do not add paths, but still retain the committed range.
  head_sha="$(git rev-parse --verify 'HEAD^{commit}' 2>/dev/null)" || return 1
  base_sha="$(git rev-parse --verify "$(gate_main_ref)^{commit}" 2>/dev/null)" || return 1
  merge_base_sha="$(git merge-base "$base_sha" "$head_sha" 2>/dev/null)" || return 1
  committed="$(git diff --name-only "$merge_base_sha" "$head_sha" 2>/dev/null)" || return 1
  printf '%s\n%s\n%s\n' "$committed" "$staged" "$unstaged" | sort -u | sed '/^$/d'
}

configure_race_short_scope() {
  local base_sha head_sha
  export GATE_DIFF_BASE="" GATE_DIFF_HEAD=""
  gate_release_mode && return 0

  if [ -n "${GATE_BASE_SHA:-}${GATE_HEAD_SHA:-}" ]; then
    [ -n "${GATE_BASE_SHA:-}" ] && [ -n "${GATE_HEAD_SHA:-}" ] || return 0
    base_sha="$(git rev-parse --verify "$GATE_BASE_SHA^{commit}" 2>/dev/null)" || return 0
    head_sha="$(git rev-parse --verify "$GATE_HEAD_SHA^{commit}" 2>/dev/null)" || return 0
    git merge-base --is-ancestor "$base_sha" "$head_sha" 2>/dev/null || return 0
  else
    head_sha="$(git rev-parse --verify 'HEAD^{commit}' 2>/dev/null)" || return 0
    base_sha="$(git merge-base "$(gate_main_ref)" "$head_sha" 2>/dev/null)" || return 0
  fi
  export GATE_DIFF_BASE="$base_sha" GATE_DIFF_HEAD="$head_sha"
}

scope_matches() {
  local scope="$1" paths path
  if gate_release_mode; then
    return 0
  fi
  if ! paths="$(changed_paths)"; then
    return 0
  fi
  [ -n "$paths" ] || return 1
  while IFS= read -r path; do
    case "$scope:$path" in
      # Inputs read or executed by the support orchestration suite.
      script:script/*|script:tools/gate/*|script:tools/orient/*) return 0 ;;
      script:AGENTS.md|script:Makefile|script:go.mod|script:go.sum|script:go.work) return 0 ;;
      script:.github/workflows/release.yml|script:.github/workflows/release-gate.yml) return 0 ;;
      script:contracts/*|script:internal/conformance/*) return 0 ;;
      script:cmd/ioe2e/*|script:internal/racefixture/*) return 0 ;;
      script:internal/server/*|script:internal/web/app/package.json) return 0 ;;
      # script/release-gate-evidence_test.sh runs `cmd/ioe2e release-packages`, which walks
      # internal/ and cmd/ for *_test.go (cmd/ioe2e/main.go:71-72). Those test files are suite
      # inputs, so they must RUN — this case has to precede the broad internal/cmd skip below.
      script:internal/*_test.go|script:cmd/*_test.go) return 0 ;;
      # The remaining non-test sources under these classes cannot affect the orchestration tooling.
      # Anything outside them remains unclassified and therefore fails broad.
      script:README.md|script:docs/*|script:internal/*|script:cmd/*) ;;
      script:*) return 0 ;;
      # Certification builds and exercises the server, so preserve its previous
      # broad scope independently of the orchestration-only script scope.
      cert:README.md) ;;
      cert:*) return 0 ;;
      web:internal/web/*) return 0 ;;
      # The browser smoke owns a wider closure than the app-only web checks: it
      # builds and drives the real server through /web/ and its API handlers.
      webe2e:internal/web/*|webe2e:internal/server/*|webe2e:cmd/beamfall/*) return 0 ;;
      webe2e:Makefile|webe2e:go.mod|webe2e:go.sum|webe2e:go.work) return 0 ;;
      webe2e:script/web-ui-*|webe2e:script/test-process-supervisor.py) return 0 ;;
      webe2e:tools/gate/web-*|webe2e:tools/gate/web_*) return 0 ;;
      image:Dockerfile|image:go.mod|image:internal/ffmpeg/ffmpeg.pin|image:internal/ffmpeg/ffmpeg.lock|image:tools/ffmpeg/*) return 0 ;;
      contract:contracts/*|contract:internal/conformance/*|contract:internal/graph/*|contract:tools/wire-contract/*) return 0 ;;
      contract:Makefile|contract:testing/release-gates/gate-commands.tsv|contract:script/crossrepo-conformance.sh|contract:script/crossrepo-conformance_test.sh|contract:script/crossrepo-conformance_pin_test.sh|contract:script/crossrepo-conformance_interrupt_test.py) return 0 ;;
      contract:tools/gate/gate.sh|contract:tools/gate/gate_scope_test.sh) return 0 ;;
      # CORE-0947: the tone-map conformance binary is built from internal/ffmpeg
      # alone (gate_scope_test.sh proves its module closure) and runs in the
      # image's ffmpeg-runtime stage (Dockerfile, tools/ffmpeg; CORE-2497), so
      # only these inputs can change its verdict. Dispatch itself (run_docker_step) is
      # covered by gate_scope_test.sh, so gate.sh edits stay gateable without
      # Docker.
      tonemap:internal/ffmpeg/*|tonemap:go.mod|tonemap:go.sum|tonemap:tools/gate/ffmpeg-tonemap-conforming.sh) return 0 ;;
      tonemap:Dockerfile|tonemap:tools/ffmpeg/*) return 0 ;;
    esac
  done <<<"$paths"
  return 1
}

run_scoped_step() {
  local name="$1" scope="$2"
  shift 2
  if scope_matches "$scope"; then
    run_step "$name" "$@"
  else
    gate_metric "$name" skip 0 0 "scope:$scope"
    echo "SKIP $name elapsed_s=0 (no $scope changes)"
  fi
}

# CORE-0947: skip contract for steps that need a reachable Docker daemon. With
# a daemon the step always runs. Without one (a Linux gate host with no Docker,
# say) it SKIPs only when the diff provably cannot reach it; a change inside its
# scope, an unprovable diff range or release mode still runs the step, which
# then fails closed naming the missing daemon. The skip is recorded as a scope
# skip, so gate_metric refuses it in release mode.
docker_daemon_available() {
  command -v docker >/dev/null 2>&1 || return 1
  timeout 30 docker info >/dev/null 2>&1
}

# CORE-0947: fail within seconds, at the start of the gate and in preflight,
# when the tail tone-map step would need a Docker daemon that is not there.
# CORE-2546: the ffmpeg-runtime stage also needs Buildx for BUILDPLATFORM.
tonemap_docker_precondition() {
  if docker_daemon_available; then
    if ! docker buildx version >/dev/null 2>&1; then
      cat >&2 <<'MSG'
tone-map Docker precondition: Docker Buildx is required (docker buildx version failed).
Install the Buildx CLI plugin (for example, brew install docker-buildx) and link
docker-buildx into ~/.docker/cli-plugins.
MSG
      return 1
    fi
    echo "tone-map Docker precondition: daemon reachable and Buildx available; the pinned FFmpeg tone-map step will run"
    return 0
  fi
  if ! scope_matches tonemap; then
    echo "tone-map Docker precondition: no Docker daemon, but this change cannot reach the tone-map inputs; the step will SKIP"
    return 0
  fi
  cat >&2 <<'MSG'
tone-map Docker precondition: no reachable Docker daemon, and this run needs the
pinned FFmpeg tone-map conformance step (the change touches its inputs, the diff
range is unprovable, or this is a release gate). The step builds the image's
ffmpeg-runtime stage from internal/ffmpeg/ffmpeg.lock and runs in it.
Fix: start a Docker daemon and rerun. macOS with colima: `colima start`, then
`docker context use colima` or export DOCKER_HOST=unix://$HOME/.colima/default/docker.sock.
Linux: start dockerd (or gate this change on a host that has one).
MSG
  return 1
}

run_docker_step() {
  local name="$1" scope="$2"
  shift 2
  if docker_daemon_available || scope_matches "$scope"; then
    run_step "$name" "$@"
  else
    gate_metric "$name" skip 0 0 "scope:$scope:no-docker-daemon"
    echo "SKIP $name elapsed_s=0 (no Docker daemon and no $scope changes; run on a Docker host to exercise it)"
  fi
}

# CORE-1039: skip contract for steps that can only pass on macOS. The web UI E2E
# smoke requires every visual-parity state to pass, and its goldens are
# macOS-rendered (CORE-1112), so on any other host it fails by construction.
# There it SKIPs with that reason, recorded as a scope skip; release mode runs
# it anyway and fails closed. The binding gate runs on macOS.
macos_host() {
  [ "$(uname -s 2>/dev/null)" = Darwin ]
}

# run_compose_step NAME CMD...: a step that renders Docker Compose files. `make gate-linux`
# (GATE_LINUX=1) on a host without Compose, such as the Docker-less gate host, hands it to the Mac
# with a SKIP line that script/gate-host.sh runs there; every other gate still requires Compose.
run_compose_step() {
  local name="$1"
  shift
  if [[ "${GATE_LINUX:-0}" == "1" ]] && ! docker compose version >/dev/null 2>&1; then
    gate_metric "$name" skip 0 0 "scope:compose:no-compose"
    echo "SKIP $name elapsed_s=0 (needs a macOS host: no Docker Compose here to render the public stack; a routed gate runs it on the Mac, a bare gate-linux leaves it unrun)"
  else
    run_step "$name" "$@"
  fi
}

run_macos_step() {
  local name="$1" scope="$2"
  shift 2
  # Out of scope it skips as on macOS, so a routed gate (script/gate-host.sh) hands the Mac only
  # a smoke the change can reach.
  if macos_host || gate_release_mode || ! scope_matches "$scope"; then
    run_scoped_step "$name" "$scope" "$@"
  else
    gate_metric "$name" skip 0 0 "scope:$scope:not-macos"
    echo "SKIP $name elapsed_s=0 (needs a macOS host: its visual-parity goldens are macOS-rendered, CORE-1112; the binding gate runs it on macOS)"
  fi
}

run_web_app() {
  local script="$1"
  if ! command -v npm >/dev/null 2>&1; then
    echo "ERROR: npm not found — canonical web app checks are release-gating; install npm" >&2
    return 1
  fi
  if [[ ! -d internal/web/app/node_modules ]]; then
    npm --prefix internal/web/app ci --no-audit --no-fund
  fi
  npm --prefix internal/web/app run "$script"
}

run_cert_demo_tests() {
  run_step "certification demo server test" script/cert-demo-server_test.sh
  run_step "certification demo server smoke test" script/cert-demo-server-smoke_test.sh
}

# GATE-PREFLIGHT-1: the fail-fast lane (`make gate-preflight`).
#
# On 2026-07-30 five of six LANDCHAIN gate rounds died in a step that costs
# seconds — a roadmap data lint, the compile-budget schedule golden, the
# AGENTS.md line cap, gosec — after the run had already paid up to 30 minutes of
# compile, coverage and race lanes. Every one of those verdicts was available
# before the expensive tail started.
#
# Membership rule: a step belongs here when it is a selftest or a static
# data/convention lint whose measured median in `.agent-evidence/gate-runs.jsonl`
# is seconds, and it is NOT a Go test, race, coverage, image-build or web-build
# lane. `make lint` is in: gosec is one of the named 2026-07-30 casualties and a
# linter is none of the excluded lanes (it is the only member whose cold-cache
# cost is minutes rather than seconds).
#
# This lane does not replace the gate and is not a receipt: it is a strict
# subset, it runs the SAME command for each member as the full gate does (proved
# line by line by tools/gate/gate_scope_test.sh), and its evidence is written
# under a distinct kind (gate_evidence_kind) so it can never be read as one.
#
# Membership is spelled `preflight_step` rather than `run_step` for one reason:
# the compile-budget manifest selftest asserts that each gate step is REGISTERED
# in the gate body exactly once, and a second literal `run_step "<name>" <cmd>`
# line would break that structural invariant while changing nothing about what
# runs. The wrapper keeps registration single-sourced and makes membership in
# this lane greppable.
full_gate_only_step() { run_step "$@"; }
preflight_step() { run_step "$@"; }
preflight_scoped_step() { run_scoped_step "$@"; }

run_gate_preflight_steps() {
  preflight_step "tone-map Docker precondition" tonemap_docker_precondition
  # CORE-1318: a cheap check that used to surface only after a ~25 min gate.
  # Consumer-pin freshness also runs in preflight now, from gate-entry.sh.
  # CORE-4736: ordered as in run_outer_checks, before the web smoke.
  preflight_step "feature-coverage ratchet" feature_coverage_ratchet
  preflight_step "release workflow pins check" make release-workflow-pins-check
  preflight_step "contract registry check" python3 script/check-contract-registry.py
  preflight_step "quarantine manifest" script/check-quarantine.sh
  preflight_step "gate fixture guard selftest" python3 script/gate_fixture_guard_test.py
  preflight_step "API docs drift selftest" python3 script/check_api_docs_test.py
  preflight_step "API docs drift" python3 script/check-api-docs.py
  preflight_step "fuzz manifest selftest" python3 script/fuzz_manifest_test.py
  preflight_step "fuzz manifest" go run ./tools/fuzzmanifest
  preflight_step "mutation policy selftest" python3 script/mutation_policy_test.py
  preflight_step "mutation policy history" python3 script/mutation-policy.py
  preflight_step "mutation runner selftest" python3 script/mutation_runner_test.py
  preflight_step "process supervisor token selftest" python3 script/process_supervisor_token_test.py
  preflight_step "SHA-256 manifest selftest" python3 script/sha256_manifest_test.py
  preflight_step "SHA-256 manifest validation" python3 script/sha256-manifest.py validate internal/conformance/testdata/goldens.sha256
  preflight_step "subtitle manifest validation" python3 script/sha256-manifest.py validate internal/conformance/testdata/subtitle_selection/manifest.sha256
  preflight_step "runtime image buildability selftest" tools/gate/image-buildability_test.sh
  preflight_step "linux crossbuild selftest" tools/gate/linux-crossbuild_test.sh
  preflight_step "linux crossbuild" tools/gate/linux-crossbuild.sh
  preflight_step "gofmt" bash -c 'unformatted=$(gofmt -l cmd internal tools 2>/dev/null || true); if [[ -n "$unformatted" ]]; then echo "gofmt needed:" >&2; echo "$unformatted" >&2; exit 1; fi'
  preflight_step "golangci-lint (staticcheck + gosec)" make lint
  preflight_step "client DRM/EME invariant" script/client-drm-eme-check.sh
  preflight_step "scenario ledger" go run ./cmd/scenariocheck -strict
  preflight_step "E2E smoke (io-ops ledger)" go run ./cmd/ioe2e check
  preflight_step "egress silent-gap linter" go run ./cmd/ioe2e egress-lint
  preflight_scoped_step "support script tests" script run_support_orchestration_tests
  preflight_step "hardcoded-string gate" tools/gate/hardcoded-strings.sh
  preflight_step "AGPL forbidden-symbol gate selftest" tools/gate/agpl-forbidden-symbols_test.sh
  preflight_step "AGPL forbidden-symbol gate" tools/gate/agpl-forbidden-symbols.sh
  preflight_step "secret scan selftest" tools/gate/secret-scan_test.sh
  preflight_step "secret scan (Core + present siblings; best-effort)" tools/gate/secret-scan.py
  preflight_step "App Store firewall static gate selftest" script/app-store-firewall-static-check_test.sh
  preflight_step "App Store firewall static gate" script/app-store-firewall-static-check.sh
  preflight_step "Live TV store policy selftest" python3 tools/gate/live_tv_store_policy_test.py
  preflight_step "Live TV store policy gate" python3 tools/gate/live-tv-store-policy.py --allow-missing-repos
  preflight_step "vidparity HDR tone-map gate selftest" tools/gate/vidparity-hdr-tonemap-gate_test.sh
  preflight_step "doc-links gate selftest" tools/gate/check-doc-links_test.sh
  preflight_step "doc-links gate" tools/gate/check-doc-links.sh
  preflight_step "gate scope selftest" run_gate_scope_selftest
  preflight_step "tracked-vs-gitignore gate selftest" tools/gate/tracked-vs-gitignore_test.sh
  preflight_step "tracked-vs-gitignore gate" tools/gate/tracked-vs-gitignore.sh
  preflight_step "go-test -count=1 audit gate selftest" tools/gate/go-test-count1-check_test.sh
  preflight_step "go-test -count=1 audit gate" tools/gate/go-test-count1-check.sh
  preflight_step "compile budget manifest selftest" tools/gate/compile-budget-manifest_test.sh
  preflight_step "subtitleingest stdlib-only selftest" tools/gate/subtitleingest-stdlib-check_test.sh
  preflight_step "subtitleingest stdlib-only gate" tools/gate/subtitleingest-stdlib-check.sh
  preflight_step "scale fixture throughput gate selftest" tools/gate/scale-fixture-throughput_test.sh
  preflight_step "backup AGPL firewall gate selftest" tools/gate/backup-agpl-firewall_test.sh
  preflight_step "backup AGPL firewall gate" tools/gate/backup-agpl-firewall.sh
  # BKUP-CHAIN-1-RESIDUAL-1: the preflight lane must mirror every non-excluded full-gate
  # step (gate scope selftest rule 1), so the three bounded backup selftests and the
  # PR-scoped drill registered below are members here too, same names + commands.
  preflight_step "backup fixture staleness gate selftest" tools/gate/backup-fixture-staleness_test.sh
  preflight_step "backup restore trigger gate selftest" tools/gate/backup-restore-trigger_test.sh
  preflight_step "backup restore drill scope gate selftest" tools/gate/backup-restore-drill-scope_test.sh
  preflight_step "backup restore drill (PR-scoped)" tools/gate/backup-restore-drill-pr.sh
  preflight_step "internet-exposure gate" tools/gate/internet-exposure.sh
  preflight_step "openspec validate gate" tools/gate/openspec-validate.sh
  preflight_scoped_step "design token drift gate" web node tools/gate/design-token-drift.mjs
}

run_outer_checks() {
  if [[ "${GATE_PREFLIGHT:-0}" == "1" ]]; then
    return
  fi
  # CORE-0977: the only browser smoke pass. Its global-setup rebuilds the web
  # bundle and server binary from source, so no later gate step can change what
  # it tests; the late "second pass" (re-added by GATE-OUTER-COORDINATION-1 after
  # GATE-WEB-E2E-DEDUP-1 removed it) repeated identical inputs and is gone.
  # CORE-2049: instant precondition first, so a missing Docker daemon fails in
  # seconds instead of after the multi-minute smoke.
  run_step "tone-map Docker precondition" tonemap_docker_precondition
  # ADR-0121 Pillar A: the feature-coverage ratchet is the per-target
  # anti-regression floor committed in testing/feature-coverage-ratchet.json.
  # Per-area strictness fails closed on any missing cell in a named area. API,
  # ingest, legal, and onboarding are 100% today, so locking them costs nothing
  # and is strictly stronger than the ratchet's aggregate per-target count: one
  # proven cell cannot be silently traded for a newly proven cell. Adding an area
  # requires that area to be at 100%, or the gate goes red.
  # CORE-4736: the ratchet reads sibling client checkouts (../beamfall-web and
  # others), so a missing sibling fails here in seconds instead of after the
  # smoke. Same command and strictness as before; it only runs earlier.
  run_step "feature-coverage ratchet" feature_coverage_ratchet
  run_macos_step "web UI E2E smoke (pre-gate)" webe2e make web-ui-e2e-smoke
  run_step "release workflow pins check" make release-workflow-pins-check
  full_gate_only_step "vulnerability check" make vuln-check
  run_step "contract registry check" python3 script/check-contract-registry.py
}

validate_gate_mode
gate_full_rss_start

if [[ "${GATE_CERT_DEMO_ONLY:-}" == "1" ]]; then
  run_cert_demo_tests
  GATE_EXIT_OK=1
  exit 0
fi

run_outer_checks

# The preflight lane exits here: nothing below this point is reachable in
# preflight mode, so the full gate's own body is untouched by it.
if [[ "${GATE_PREFLIGHT:-0}" == "1" ]]; then
  run_gate_preflight_steps
  echo "gate-preflight: green"
  GATE_EXIT_OK=1
  exit 0
fi

# ADR-0121 §6: quarantine manifest — fails if any entry is expired or has no
# expiresAt (unbounded quarantine is prohibited); also fails if entry count
# exceeds the hard cap. Runs first so a stale quarantine is caught before tests.
run_step "quarantine manifest" script/check-quarantine.sh
run_step "gate fixture guard selftest" python3 script/gate_fixture_guard_test.py
run_step "API docs drift selftest" python3 script/check_api_docs_test.py
run_step "API docs drift" python3 script/check-api-docs.py
run_step "fuzz manifest selftest" python3 script/fuzz_manifest_test.py
run_step "fuzz manifest" go run ./tools/fuzzmanifest
run_step "mutation policy selftest" python3 script/mutation_policy_test.py
run_step "mutation policy history" python3 script/mutation-policy.py
run_step "mutation runner selftest" python3 script/mutation_runner_test.py
run_step "process supervisor token selftest" python3 script/process_supervisor_token_test.py
run_step "SHA-256 manifest selftest" python3 script/sha256_manifest_test.py
run_step "SHA-256 manifest validation" python3 script/sha256-manifest.py validate internal/conformance/testdata/goldens.sha256
run_step "subtitle manifest validation" python3 script/sha256-manifest.py validate internal/conformance/testdata/subtitle_selection/manifest.sha256

# Build only the host-architecture production runtime stage when one of its
# version-bearing inputs changes. The synthetic build context avoids private
# module credentials; the target separately executes the pinned toolchains.
run_step "runtime image buildability selftest" tools/gate/image-buildability_test.sh
run_scoped_step "runtime image buildability" image make image-buildability-check
# A Linux-only build break must not ship green from a darwin host: compile for
# linux/amd64 and linux/arm64 on every gate, unscoped (BUGREV0926-FU-CORE-GATE-LINUX-CROSSBUILD-1).
run_step "linux crossbuild selftest" tools/gate/linux-crossbuild_test.sh
run_step "linux crossbuild" tools/gate/linux-crossbuild.sh

run_step "gofmt" bash -c 'unformatted=$(gofmt -l cmd internal tools 2>/dev/null || true); if [[ -n "$unformatted" ]]; then echo "gofmt needed:" >&2; echo "$unformatted" >&2; exit 1; fi'
run_step "web app build" run_web_app verify:build
# Run the web unit tests before the long Go steps, so a failure shows up in
# minutes instead of at the end of the gate (CORE-5002).
run_scoped_step "web app typecheck + tests" web run_web_app test

# GATE-COMPILE-BUDGET-1: lint has a hard five-minute deadline, so let its cold
# type-analysis graph finish first. Besides preventing the other compiler jobs
# from starving lint, that pass warms the shared Go build cache. The initial
# overlapping wave is then capped at three jobs; refill each slot as its
# measured incumbent finishes instead of imposing a full-wave barrier.
start_parallel_step pid_golangci_lint "golangci-lint (staticcheck + gosec)" make lint
wait_parallel "$pid_golangci_lint"
start_parallel_step pid_go_build "go build" go build ./...

# ADR-0121 Pillar B (TEST-CORE-2): fuzz targets run against committed seed
# corpora deterministically to catch immediate crashes on seeds. Active fuzzing
# runs in the nightly/release tiers, not the local serial gate.
start_parallel_step pid_fuzz "fuzz" make fuzz
start_parallel_step pid_capability_manifest "capability manifest" script/capability-manifest-check.sh
wait_parallel "$pid_fuzz"
start_parallel_step pid_go_vet "go vet" go vet ./...
wait_parallel "$pid_go_build"
start_parallel_step pid_client_drm "client DRM/EME invariant" script/client-drm-eme-check.sh

wait_parallel "$pid_capability_manifest"
start_parallel_step pid_scenario_ledger "scenario ledger" go run ./cmd/scenariocheck -strict
wait_parallel "$pid_go_vet" "$pid_client_drm" "$pid_scenario_ledger"

# ADR-0121 §4: per-package line-coverage floor — fails if any package drops
# below its committed floor in testing/coverage-floor.json. Seeded 3pp below
# the measured baseline; lower a floor intentionally with a commit message
# explaining the regression. This also runs `go test -coverprofile ./...`, so
# there is no separate uninstrumented `go test ./...` pass above.
# Run the tagged lane first: capability-manifest-check has just warmed that
# build graph. Sequencing prevents the tagged and coverage compilers from
# peaking together and lets both reuse the persistent Go build cache.
run_step "go test -tags beamfall_appstore conformance capabilities graph" go test -tags beamfall_appstore -count=1 ./internal/conformance ./internal/capabilities ./internal/graph
run_scoped_step "ADR-0122 cross-repo wire conformance" contract make crossrepo-conformance
# CORE-0980: a large enough host runs this step beside race-prove and
# race-short; any other host runs it alone and the race steps further down.
gate_choose_go_lanes
if [ "$GATE_GO_LANES" = overlap ]; then
  run_overlapped_go_lanes
else
  run_step "go test + line-coverage ratchet" go run ./cmd/covratchet -floor testing/coverage-floor.json
fi

# Real-encoder wall-clock SLOs run only after mandatory parallel work drains,
# the overlapped lanes above included;
# coverage still exercises the deterministic budget classification above.
run_step "playback transcode latency budgets" env BEAMFALL_PERF=1 BEAMFALL_PERF_LOAD_WORKERS=1 GOMAXPROCS=2 go test ./internal/playback -run '^Test(TranscodeLatencyBudgetsOnReferenceClip|InjectedPlaybackLatencyRegressionReds)$' -v -count=1 -timeout 45s
run_docker_step "pinned FFmpeg tone-map conformance" tonemap make ffmpeg-tonemap-conforming
# CORE-4769: the Live TV Dev fixtures compile only under beamfall_dev_live, so
# the coverage pass above never runs their tests.
run_step "Live TV Dev tagged tests" go test -tags beamfall_dev_live -count=1 ./internal/app/devlive ./internal/app -run '^Test(PrivatePlayout|DevelopmentLive|LivePreview|LiveReadV1)'

# The script-scoped orchestration suites are process-heavy. Keep them in the
# serial tail on every host: overlapping roadmap fixtures with race-short made
# both slower and multiplied their resident-memory demand on swapless hosts.

# ADR-0121 §3 (TEST-CORE-1): the `-race` subset runs IN this gate. It was
# previously skipped here on the grounds that a separate CI lane preserved a
# merge-blocking signal — but hosted GitHub Actions is not a merge gate
# (operator decision, 2026-07-22; see AGENTS.md §Testing contract), so that lane
# was no signal and `-race` was running nowhere in the merge path. §3 prescribes
# exactly this shape: a `-short` race subset in-gate, full `-race ./...` nightly
# (`make race-full`). Measured 2026-07-24: race-short ~8m under load, race-prove
# ~0.5s. graph/store stay excluded — they time out under the detector (§3).
#
# race-prove runs FIRST and is nearly free: it asserts the detector actually
# fires on a deliberately-racy fixture. Without it a green race-short cannot be
# distinguished from a detector that silently is not running.
#
# On a large host both already ran beside coverage (run_overlapped_go_lanes).
if [ "$GATE_GO_LANES" != overlap ]; then
  run_step "race-prove" make race-prove
  configure_race_short_scope
  run_step "race-short" make race-short
fi

# ADR-0121 §5 (TEST-CORE-4): E2E smoke — io-ops ledger completeness check.
# Runs `cmd/ioe2e check`: cross-references every exported *ffmpeg.Runner method,
# `// io:<id>` markers in test sources, and testing/io-ops.yaml; fails if any
# op is uncovered, un-ignored, and undocumented-blocked. No ffmpeg or network
# required — pure static analysis + YAML. Fast (<2 s). A missing marker or
# undocumented gap reds this step and therefore reds the gate.
run_step "E2E smoke (io-ops ledger)" go run ./cmd/ioe2e check

# D2 egress silent-gap linter: AST-scans the production internal/ tree for raw
# http.Client constructions and reds the gate on any whose package has no egress
# op in testing/io-ops.yaml and no //io:ignore — catching a new egress added
# without a ledger entry. Pure static analysis, no network. Fast (<2 s).
run_step "egress silent-gap linter" go run ./cmd/ioe2e egress-lint

run_scoped_step "support script tests" script run_support_orchestration_tests

if scope_matches cert; then
  run_cert_demo_tests
else
  gate_metric "certification demo server test" skip 0 0 "scope:cert"
  echo "SKIP certification demo server test elapsed_s=0 (no cert changes)"
  gate_metric "certification demo server smoke test" skip 0 0 "scope:cert"
  echo "SKIP certification demo server smoke test elapsed_s=0 (no cert changes)"
fi

# ADR-0034 §4: a hardcoded user-facing string is a CI-greppable defect. Pure
# grep over the React web UI source, anchored on the locale catalog
# (strings.ts). Plugin display strings are
# locale maps enforced by the Go type system (go build, above), so they need no
# grep here. Deterministic and fast; see the script header for full scope.
run_step "hardcoded-string gate" tools/gate/hardcoded-strings.sh

# ADR-0024 / invariant #7: entitlement, billing, account, and licensing code
# belongs in the proprietary cloud/client repos, never in AGPL Core.
run_step "AGPL forbidden-symbol gate selftest" tools/gate/agpl-forbidden-symbols_test.sh
run_step "AGPL forbidden-symbol gate" tools/gate/agpl-forbidden-symbols.sh
run_step "secret scan selftest" tools/gate/secret-scan_test.sh
run_step "secret scan (Core + present siblings; best-effort)" tools/gate/secret-scan.py
run_step "App Store firewall static gate selftest" script/app-store-firewall-static-check_test.sh
run_step "App Store firewall static gate" script/app-store-firewall-static-check.sh
run_step "Live TV store policy selftest" python3 tools/gate/live_tv_store_policy_test.py
run_step "Live TV store policy gate" python3 tools/gate/live-tv-store-policy.py --allow-missing-repos

# ADR-0075 Amendment 2026-07-26: planted-red coverage for the GA hardware HDR
# tone-mapping launch gate. The gate itself is release-only (it stays RED until
# a named approver signs real two-host hardware runs), so its SELFTEST is what
# keeps it honest in the merge gate: every case plants one defect into evidence
# the gate accepts, and a green run proves it discriminates rather than that it
# is inert.
run_step "vidparity HDR tone-map gate selftest" tools/gate/vidparity-hdr-tonemap-gate_test.sh


# fixes.md 2026-07-06 "Reviewer-flagged guard scripts": would have caught
# ARCHITECTURE.md/TESTING.md's phantom `internal/ffmpeg/ffmpeg.pin` citation
# before ab70b0ab fixed it docs-side. Walks current onboarding, architecture,
# API, glossary, design, operations, security, ADR-index, and plans-index docs
# for dangling repo-relative Markdown links and backtick-quoted tree paths.
# Historical/future corpora stay outside this current-doc gate; known designed
# gaps are allowlisted in the script itself.
run_step "doc-links gate selftest" tools/gate/check-doc-links_test.sh
run_step "doc-links gate" tools/gate/check-doc-links.sh

# fixes.md 2026-07-06 "Reviewer-flagged guard scripts": catches half-tracked
# drift where a path is both `git`-tracked and `.gitignore`-matched (the
# `internal/web/app-dist/` / OSS-16 class — a stale tracked snapshot behind
# an ignore rule added after the fact). Known debt is allowlisted in the
# script; a NEW hit reds the gate.
run_step "gate scope selftest" run_gate_scope_selftest
run_step "tracked-vs-gitignore gate selftest" tools/gate/tracked-vs-gitignore_test.sh
run_step "tracked-vs-gitignore gate" tools/gate/tracked-vs-gitignore.sh

# GATE-GOCACHE-PERSIST-1: gate_latest.py defaults GOCACHE to a persistent,
# reused directory instead of a fresh-then-discarded tempdir. That makes
# `go test`'s own result cache load-bearing, so every executable `go test`
# call under tools/ and script/ must carry -count=1 (else a warm cache could
# silently replay a stale PASS instead of re-running) — fails closed on
# future additions that omit it.
run_step "go-test -count=1 audit gate selftest" tools/gate/go-test-count1-check_test.sh
run_step "go-test -count=1 audit gate" tools/gate/go-test-count1-check.sh
run_step "compile budget manifest selftest" tools/gate/compile-budget-manifest_test.sh
run_step "subtitleingest stdlib-only selftest" tools/gate/subtitleingest-stdlib-check_test.sh
run_step "subtitleingest stdlib-only gate" tools/gate/subtitleingest-stdlib-check.sh

# GCR-038-A: prove the DSCALE-1 cached-corpus throughput evaluator accepts
# healthy raw timings and rejects a deterministic regression fixture.
run_step "scale fixture throughput gate selftest" tools/gate/scale-fixture-throughput_test.sh

# ADR-0115 §5: Core backup exposes only accountless, vendor-neutral BYO
# primitives. Hosted Store/Premium/account decisions stay cloud/client-only.
run_step "backup AGPL firewall gate selftest" tools/gate/backup-agpl-firewall_test.sh
run_step "backup AGPL firewall gate" tools/gate/backup-agpl-firewall.sh

# BKUP-CHAIN-1-RESIDUAL-1 r2 gap 2: these two selftests proved their own
# red (staleness drift, trigger selection) but were never registered here —
# both are bounded shell selftests (seconds), so they run unconditionally,
# no env-var opt-in.
run_step "backup fixture staleness gate selftest" tools/gate/backup-fixture-staleness_test.sh
run_step "backup restore trigger gate selftest" tools/gate/backup-restore-trigger_test.sh
run_step "backup restore drill scope gate selftest" tools/gate/backup-restore-drill-scope_test.sh

# BKUP-CHAIN-1-RESIDUAL-1 r2 gap 3: the trigger selector (above) could only
# ever be invoked by hand — nothing computed this lane's real changed-path
# list and fed it in, so the restore drill never actually blocked a merge.
# tools/gate/backup-restore-drill-pr.sh computes that list via
# backup-restore-drill-scope.sh and runs backup-restore-drill.sh --mode pr
# (every committed corpus for matching lanes, sub-second "none" otherwise;
# crash-injection stays release-gate-only via `make backup-restore-drill`).
# It is a script so the same single-line command registers in the preflight lane.
run_step "backup restore drill (PR-scoped)" tools/gate/backup-restore-drill-pr.sh

run_compose_step "internet-exposure gate" tools/gate/internet-exposure.sh
run_step "openspec validate gate" tools/gate/openspec-validate.sh

run_scoped_step "design token drift gate" web node tools/gate/design-token-drift.mjs

GATE_EXIT_OK=1
echo "gate: green"
