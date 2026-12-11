#!/usr/bin/env bash
# web-text-expansion-gate.sh — GCR-011-C-WEB release target (`make web-text-expansion-gate`).
#
# The real-browser arm of the text-expansion gate (docs/design/text-expansion-gate.md,
# docs/release/localization-text-expansion-gate.md). It:
#   1. builds the web app with `vite build --mode pseudo-stress` into a private
#      directory outside app-dist, so the embedded bundle never carries it;
#   2. builds the normal production bundle the same way and refuses it if it
#      carries the pseudo marker (the mode must fold away at build time);
#   3. runs the `text-expansion` (English plus the negative clip and overlap
#      fixtures) and `text-expansion-stress` (browse, detail, player, setup and
#      Console under the pseudo bundle) Playwright projects in Chromium through
#      script/web-ui-e2e-full.sh;
#   4. writes an evidence record: command, commit, artifact digest, the
#      five-surface matrix and the status.
# Ordinary `make gate` keeps the jsdom arm (src/areas/a11y/text-expansion.test.tsx).
#
# Environment:
#   AGENT_EVIDENCE_DIR      evidence root (default .agent-evidence); the record
#                           lands in <root>/web-text-expansion-gate/
#   BEAMFALL_E2E_PORT       server port (default: a free one)
#
# Exit codes: 0 every check passed, non-zero otherwise.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP="${ROOT}/internal/web/app"
MARKER="⟦"

work="$(mktemp -d "${TMPDIR:-/tmp}/beamfall-web-text-expansion.XXXXXX")"
trap 'rm -rf -- "${work}"' EXIT
pseudo="${work}/pseudo-stress"
plain="${work}/production"
report="${work}/playwright.json"

evidence_root="${AGENT_EVIDENCE_DIR:-${ROOT}/.agent-evidence}/web-text-expansion-gate"
mkdir -p "${evidence_root}"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
record="${evidence_root}/${stamp}.json"
commit="$(git -C "${ROOT}" rev-parse HEAD)"
dirty="$(git -C "${ROOT}" status --porcelain -- internal/web/app script Makefile | wc -l | tr -d ' ')"

fail() {
  echo "FAIL web-text-expansion-gate: $*" >&2
  exit 1
}

cd "${APP}"
echo "==> [web-text-expansion-gate] pseudo-stress build" >&2
npx vite build --mode pseudo-stress --outDir "${pseudo}" --emptyOutDir >"${work}/pseudo-build.log" 2>&1 ||
  { cat "${work}/pseudo-build.log" >&2; fail "pseudo-stress build failed"; }
echo "==> [web-text-expansion-gate] production build" >&2
npx vite build --outDir "${plain}" --emptyOutDir >"${work}/production-build.log" 2>&1 ||
  { cat "${work}/production-build.log" >&2; fail "production build failed"; }

grep -rqF -- "${MARKER}" "${pseudo}/assets" || fail "the pseudo-stress bundle carries no STRESS expansion"
if grep -rlF -- "${MARKER}" "${plain}" >&2; then
  fail "the normal production build carries the pseudo-stress expansion"
fi

artifact_digest="$(
  cd "${pseudo}" &&
    find . -type f -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -d' ' -f1
)"

if [[ -z "${BEAMFALL_E2E_PORT:-}" ]]; then
  BEAMFALL_E2E_PORT="$(node -e 'const s=require("net").createServer();s.listen(0,"127.0.0.1",()=>{process.stdout.write(String(s.address().port));s.close()})')"
fi
export BEAMFALL_E2E_PORT

command=(script/web-ui-e2e-full.sh --project text-expansion --project text-expansion-stress "--reporter=list,json")
echo "==> [web-text-expansion-gate] ${command[*]}" >&2
status=0
(
  cd "${ROOT}"
  BEAMFALL_WEB_PSEUDO_DIST="${pseudo}" PLAYWRIGHT_JSON_OUTPUT_FILE="${report}" "${command[@]}"
) || status=$?

python3 - "${report}" "${record}" "${status}" "${commit}" "${dirty}" "${artifact_digest}" "${command[*]}" <<'PY'
import json
import sys
from pathlib import Path

report, record, status, commit, dirty, digest, command = sys.argv[1:]
SURFACES = ("browse", "detail", "player", "setup", "Console")

results = {}
try:
    payload = json.loads(Path(report).read_text(encoding="utf-8"))
except (OSError, ValueError):
    payload = {}


def walk(suite):
    for spec in suite.get("specs", []):
        for test in spec.get("tests", []):
            outcomes = [r.get("status") for r in test.get("results", [])]
            results[f"{test.get('projectName')} :: {spec.get('title')}"] = outcomes[-1] if outcomes else "notrun"
    for child in suite.get("suites", []):
        walk(child)


for suite in payload.get("suites", []):
    walk(suite)

matrix = {}
for surface in SURFACES:
    hits = [v for k, v in results.items() if k.startswith("text-expansion-stress :: ") and f"STRESS {surface} " in k]
    matrix[surface] = hits[0] if len(hits) == 1 else "missing"

complete = all(v == "passed" for v in matrix.values())
fixtures = {k.split(" :: ", 1)[1]: v for k, v in results.items() if k.startswith("text-expansion :: ")}
result = "PASS" if status == "0" and complete and fixtures and all(v == "passed" for v in fixtures.values()) else "FAIL"
Path(record).write_text(
    json.dumps(
        {
            "gate": "web-text-expansion-gate",
            "ticket": "GCR-011-C-WEB",
            "command": "make web-text-expansion-gate",
            "playwright": command,
            "commit": commit,
            "dirty_paths": int(dirty),
            "pseudo_bundle_sha256": digest,
            "browser": "chromium",
            "surfaces": matrix,
            "fixtures": fixtures,
            "playwright_exit": int(status),
            "result": result,
        },
        indent=2,
        sort_keys=True,
    )
    + "\n",
    encoding="utf-8",
)
print(f"web-text-expansion-gate: {result} evidence={record}", file=sys.stderr)
sys.exit(0 if result == "PASS" else 1)
PY
