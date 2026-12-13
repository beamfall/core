#!/usr/bin/env bash
# CORE-0719: `gate.sh --resume-from <step>` (make gate-resume STEP=...).
#   1. The real step runners skip every step before the resume point, record
#      each skip, run the step and everything after it, and label every row
#      make-gate-resume.
#   2. The real gate.sh, with its step runners swapped for recorders, reports a
#      resumed run as "gate-resume: green", never "gate: green"; refuses an
#      unknown step, a preflight, a release gate and unknown arguments; and
#      cannot be made to resume from the environment.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
GATE="$ROOT/tools/gate/gate.sh"

fail() { echo "gate_resume_test: FAIL: $*" >&2; exit 1; }

# Every step runner checks the resume point before it does anything else.
for fn in run_step run_scoped_step run_docker_step run_macos_step start_parallel_step; do
  body="$(awk -v name="$fn" '$0 ~ "^" name "\\(\\) \\{" {on=1} on {print} on && /^\}/ {exit}' "$GATE")"
  grep -q 'gate_resume_skip' <<<"$body" || fail "$fn does not honour --resume-from"
done

# 1. Real runners, stub commands.
python3 - "$GATE" "$TMP/runner.sh" <<'PY'
from pathlib import Path
import sys

text = Path(sys.argv[1]).read_text()
start = text.index("gate_signal_group() {")
end = text.index("\nchanged_paths() {")
Path(sys.argv[2]).write_text(
    "#!/usr/bin/env bash\nset -euo pipefail\nexport GATE_PROCESS_GROUP_OWNED=1\n"
    + text[start:end]
    + """
GATE_RESUME_STEP="step b"
run_step "step a" touch "$MARKS/a"
start_parallel_step pid_z "step z" touch "$MARKS/z"
wait_parallel "$pid_z"
run_step "step b" touch "$MARKS/b"
run_step "step c" touch "$MARKS/c"
[ "$GATE_RESUME_REACHED" = 1 ] || exit 9
"""
)
PY
chmod +x "$TMP/runner.sh"
export MARKS="$TMP/marks"
mkdir -p "$MARKS"
GATE_STEP_REUSE=0 GATE_RUN_ID=resume-1 AGENT_EVIDENCE_DIR="$TMP/evidence" \
  "$TMP/runner.sh" >"$TMP/runner.out" 2>&1 || { cat "$TMP/runner.out" >&2; fail "resumed runner went red"; }
[ ! -e "$MARKS/a" ] && [ ! -e "$MARKS/z" ] || fail "a step before the resume point ran"
[ -e "$MARKS/b" ] && [ -e "$MARKS/c" ] || fail "the resume step or a later step did not run"
grep -q '^SKIP step a elapsed_s=0 (before --resume-from step)$' "$TMP/runner.out" || fail "skip not reported"
grep -q '^RESUME from step b ' "$TMP/runner.out" || fail "resume point not reported"
python3 - "$TMP/evidence/gate-runs.jsonl" <<'PY'
import json
import sys

rows = [json.loads(line) for line in open(sys.argv[1], encoding="utf-8") if line.strip()]
if {row["kind"] for row in rows} != {"make-gate-resume"}:
    raise SystemExit(f"resumed rows are not labelled make-gate-resume: {rows}")
final = {row["step"]: row for row in rows}
want = {"step a": "skip", "step z": "skip", "step b": "pass", "step c": "pass"}
got = {step: final[step]["status"] for step in want if step in final}
if got != want:
    raise SystemExit(f"resume rows: want {want}, got {got}")
for step in ("step a", "step z"):
    if final[step]["command"] != "resume-from:step b":
        raise SystemExit(f"skip row does not name the resume point: {final[step]}")
PY

# 2. The real gate's control flow, runners recorded.
DISPATCH="$TMP/dispatch/tools/gate/gate.sh"
mkdir -p "$(dirname "$DISPATCH")"
sed -E 's/^(run_step|run_scoped_step|start_parallel_step|wait_parallel|gate_full_rss_start|gate_full_rss_stop|run_cert_demo_tests)\(\) \{/recorded_\1_original() {/' \
  "$GATE" >"$DISPATCH"
python3 - "$DISPATCH" <<'PY'
from pathlib import Path
import sys

path = Path(sys.argv[1])
text = path.read_text()
anchor = "\nvalidate_gate_mode\n"
if anchor not in text:
    raise SystemExit("gate_resume_test: gate.sh lost its validate_gate_mode call site")
recorders = """
record_step() {
  if [ -n "$GATE_RESUME_STEP" ] && gate_resume_skip "$1"; then return 0; fi
  printf '%s\\n' "$1" >>"$GATE_DISPATCH_LOG"
}
run_step() { record_step "$1"; }
run_scoped_step() { record_step "$1"; }
start_parallel_step() { local slot="$1"; shift; record_step "$1"; printf -v "$slot" '%s' 0; }
wait_parallel() { :; }
gate_full_rss_start() { :; }
gate_full_rss_stop() { :; }
run_cert_demo_tests() { record_step "certification demo server test"; record_step "certification demo server smoke test"; }
"""
path.write_text(text.replace(anchor, recorders + anchor, 1))
PY
chmod +x "$DISPATCH"

dispatch() {  # dispatch <name> [env assignments...] -- [gate args...]
  local name="$1" envs=()
  shift
  while [ "$1" != -- ]; do envs+=("$1"); shift; done
  shift
  : >"$TMP/$name.log"
  env -u GATE_PREFLIGHT -u GATE_MODE -u GITHUB_WORKFLOW BEAMFALL_GATE_CAPACITY_HELD=1 \
    GATE_PROCESS_SUPERVISED=1 BEAMFALL_GATE_FIXTURE_GUARDED=1 \
    AGENT_EVIDENCE_DIR="$TMP/dispatch-evidence-$name" GATE_DISPATCH_LOG="$TMP/$name.log" \
    ${envs[@]+"${envs[@]}"} "$DISPATCH" "$@" >"$TMP/$name.out" 2>&1
}

dispatch full -- || { cat "$TMP/full.out" >&2; fail "the full gate no longer completes"; }
grep -Fqx "gate: green" "$TMP/full.out" || fail "the full gate lost its green verdict"

dispatch resume -- --resume-from race-short || { cat "$TMP/resume.out" >&2; fail "resume from race-short went red"; }
if grep -Fqx "gate: green" "$TMP/resume.out"; then fail "a resumed run claimed a full gate pass"; fi
grep -q '^gate-resume: green from "race-short" (partial run' "$TMP/resume.out" || fail "resumed run lost its own verdict"
# The resumed log is exactly the full gate's suffix from race-short.
sed -n '/^race-short$/,$p' "$TMP/full.log" >"$TMP/full-suffix.log"
[ -s "$TMP/full-suffix.log" ] || fail "full gate did not record race-short"
cmp -s "$TMP/full-suffix.log" "$TMP/resume.log" || fail "resumed run is not the full gate from race-short on"
grep -q '^SKIP go build elapsed_s=0 (before --resume-from step)$' "$TMP/resume.out" || fail "skipped compile step not reported"
grep -q '"kind": *"make-gate-resume"' "$TMP/dispatch-evidence-resume/gate-runs.jsonl" || fail "resume evidence not labelled"
if grep -q '"kind": *"make-gate"[,}]' "$TMP/dispatch-evidence-resume/gate-runs.jsonl"; then
  fail "resume evidence carries the full-gate kind"
fi

dispatch equals -- --resume-from="certification demo server smoke test" \
  || { cat "$TMP/equals.out" >&2; fail "--resume-from=<step> went red"; }
grep -q '^gate-resume: green from "certification demo server smoke test"' "$TMP/equals.out" \
  || fail "--resume-from=<step> lost its verdict"

refused() {  # refused <name> <message> [env...] -- [args...]
  local name="$1" message="$2" status=0
  shift 2
  dispatch "$name" "$@" || status=$?
  [ "$status" = 64 ] || { cat "$TMP/$name.out" >&2; fail "$name: want exit 64, got $status"; }
  grep -Fq -- "$message" "$TMP/$name.out" || fail "$name: missing '$message'"
  [ ! -s "$TMP/$name.log" ] || fail "$name: ran steps before refusing"
}
refused unknown-step 'no gate step is named "no such step"' -- --resume-from "no such step"
refused missing-value '--resume-from needs a step name' -- --resume-from
refused empty-value '--resume-from needs a step name' -- --resume-from=
refused bad-arg 'unknown gate argument: --bogus' -- --bogus
refused preflight 'applies to the full gate only' GATE_PREFLIGHT=1 -- --resume-from race-short
refused release 'a release gate cannot resume' GATE_MODE=release -- --resume-from race-short

# The resume point comes only from arguments: `make gate` (the receipt command)
# takes none, so the environment cannot turn it into a partial run.
dispatch env-only GATE_RESUME_STEP=race-short -- || fail "env-only run went red"
grep -Fqx "gate: green" "$TMP/env-only.out" || fail "environment turned the gate into a resumed run"
cmp -s "$TMP/full.log" "$TMP/env-only.log" || fail "environment changed the full gate's step set"

echo "gate_resume_test: PASS"
