#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/nightly-freshness-test.XXXXXX")"
# bash 3.2 (macOS) runs the EXIT trap with status 0 after a `set -u` expansion
# error, and the script then exits 0; only reaching the last line passes.
completed=0
trap 'rm -rf "$tmp"; [ "$completed" = 1 ] || exit 1' EXIT
source_repo="$tmp/source-repo"
git init -q -b main "$source_repo"
git -C "$source_repo" config user.name "Nightly Freshness Test"
git -C "$source_repo" config user.email "nightly-freshness@example.invalid"
git -C "$source_repo" commit -q --allow-empty -m source
source_commit="$(git -C "$source_repo" rev-parse HEAD)"
git -C "$source_repo" switch -q --orphan wrong-source
git -C "$source_repo" commit -q --allow-empty -m wrong-source
wrong_source_commit="$(git -C "$source_repo" rev-parse HEAD)"
git -C "$source_repo" switch -q main

expect_check_failure() {
  local tier="$1" pattern="$2"
  if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" NIGHTLY_FRESHNESS_TIERS="$tier" "$ROOT/script/nightly-freshness.sh" check > "$tmp/$tier.out" 2>&1; then
    echo "FAIL $tier planted-red evidence passed" >&2
    exit 1
  fi
  grep -q "$pattern" "$tmp/$tier.out"
}

expect_web_ui_record_failure() {
  local label="$1"
  shift
  rm -f "$tmp/web-ui-e2e-smoke.json"
  if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" \
    "$ROOT/script/nightly-freshness.sh" record --tier web-ui-e2e-smoke "$@" \
    >"$tmp/web-ui-record-$label.out" 2>&1; then
    echo "FAIL web-ui-e2e-smoke $label record passed" >&2
    exit 1
  fi
  grep -Fqx \
    'FAIL web-ui-e2e-smoke public green record disabled; script/web-ui-e2e-smoke.sh owns full-inventory publication' \
    "$tmp/web-ui-record-$label.out"
  [ ! -e "$tmp/web-ui-e2e-smoke.json" ] || {
    echo "FAIL web-ui-e2e-smoke $label record published evidence" >&2
    exit 1
  }
}

expect_web_compat_record_failure() {
  local label="$1"
  shift
  rm -f "$tmp/web-compat-nightly.json"
  if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" \
    "$ROOT/script/nightly-freshness.sh" record --tier web-compat-nightly "$@" \
    >"$tmp/web-compat-record-$label.out" 2>&1; then
    echo "FAIL web-compat-nightly $label record passed" >&2
    exit 1
  fi
  grep -Fqx \
    'FAIL web-compat-nightly public green record disabled; script/web-compat-nightly.sh owns executed-test publication' \
    "$tmp/web-compat-record-$label.out"
  [ ! -e "$tmp/web-compat-nightly.json" ] || {
    echo "FAIL web-compat-nightly $label record published evidence" >&2
    exit 1
  }
}

web_ui_provenance="$tmp/web-ui-e2e-provenance.json"
node --input-type=module - \
  "$ROOT/internal/web/app/e2e/lib/required-visual-parity-states.mjs" \
  "$web_ui_provenance" <<'NODE'
import { createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const manifest = await import(pathToFileURL(process.argv[2]).href);
const required = manifest.REQUIRED_VISUAL_PARITY_STATE_ATTACHMENTS;
writeFileSync(
  process.argv[3],
  JSON.stringify({
    schemaVersion: 1,
    manifestSHA256: createHash("sha256").update(JSON.stringify(required)).digest("hex"),
    requiredCount: 33,
    passedCount: 33,
    states: required.map((id) => ({ id, status: "passed" })),
  }),
);
NODE

expect_web_ui_record_failure direct
expect_web_ui_record_failure copied-valid --provenance "$web_ui_provenance"

web_compat_provenance="$tmp/web-compat-provenance.json"
python3 - "$web_compat_provenance" <<'PY'
import json
import sys

json.dump(
    {
        "host": {"os": "darwin", "release": "test", "arch": "arm64"},
        "playwrightVersion": "1.60.0",
        "source": "package-lock.json + playwright-core/browsers.json",
        "browsers": [
            {"name": "firefox", "revision": "1", "browserVersion": "1"},
            {"name": "webkit", "revision": "2", "browserVersion": "2"},
        ],
        "executedTestCount": 4,
    },
    open(sys.argv[1], "w", encoding="utf-8"),
)
PY
expect_web_compat_record_failure direct
expect_web_compat_record_failure copied-valid --provenance "$web_compat_provenance"

env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" \
  "$ROOT/script/nightly-freshness.sh" record --tier web-ui-e2e-smoke --status red >/dev/null
expect_check_failure web-ui-e2e-smoke '^FAIL web-ui-e2e-smoke status=red '

python3 - "$web_ui_provenance" "$tmp/web-ui-e2e-smoke.json" "$source_commit" <<'PY'
import datetime as dt
import json
import sys

provenance = json.load(open(sys.argv[1], encoding="utf-8"))
payload = {
    "commit": sys.argv[3],
    "sourceCommit": sys.argv[3],
    "repo": "beamfall",
    "status": "green",
    "tier": "web-ui-e2e-smoke",
    "timestamp": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "provenance": provenance,
}
json.dump(payload, open(sys.argv[2], "w", encoding="utf-8"))
PY
env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" \
  "$ROOT/script/nightly-freshness.sh" check --tier web-ui-e2e-smoke \
  | grep -q '^PASS web-ui-e2e-smoke '

cp "$tmp/web-ui-e2e-smoke.json" "$tmp/web-ui-e2e-smoke.good.json"
python3 - "$tmp/web-ui-e2e-smoke.json" <<'PY'
import json
import sys

path = sys.argv[1]
payload = json.load(open(path, encoding="utf-8"))
payload["provenance"]["states"][0]["status"] = "skipped"
json.dump(payload, open(path, "w", encoding="utf-8"))
PY
expect_check_failure web-ui-e2e-smoke '^FAIL web-ui-e2e-smoke invalid_web_ui_e2e_provenance '

cp "$tmp/web-ui-e2e-smoke.good.json" "$tmp/web-ui-e2e-smoke.json"
python3 - "$tmp/web-ui-e2e-smoke.json" <<'PY'
import json
import sys

path = sys.argv[1]
payload = json.load(open(path, encoding="utf-8"))
payload["provenance"]["states"].pop()
json.dump(payload, open(path, "w", encoding="utf-8"))
PY
expect_check_failure web-ui-e2e-smoke '^FAIL web-ui-e2e-smoke invalid_web_ui_e2e_provenance '

env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" "$ROOT/script/nightly-freshness.sh" record --tier green >/dev/null
env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" NIGHTLY_FRESHNESS_TIERS=green "$ROOT/script/nightly-freshness.sh" check | grep -q '^PASS green '

rm "$tmp/green.json"
if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" NIGHTLY_FRESHNESS_TIERS=green "$ROOT/script/nightly-freshness.sh" check > "$tmp/missing.out" 2>&1; then
  echo "FAIL missing evidence passed" >&2
  exit 1
fi
grep -q '^FAIL green missing ' "$tmp/missing.out"

env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" "$ROOT/script/nightly-freshness.sh" record --tier red --status red >/dev/null
if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" NIGHTLY_FRESHNESS_TIERS=red "$ROOT/script/nightly-freshness.sh" check > "$tmp/red.out" 2>&1; then
  echo "FAIL red evidence passed" >&2
  exit 1
fi
grep -q '^FAIL red status=red ' "$tmp/red.out"

python3 - "$tmp/web-compat-nightly.json" "$source_commit" <<'PY'
import datetime as dt
import json
import sys
payload = {
    "commit": sys.argv[2],
    "sourceCommit": sys.argv[2],
    "repo": "beamfall",
    "status": "green",
    "tier": "web-compat-nightly",
    "timestamp": (dt.datetime.now(dt.timezone.utc) - dt.timedelta(hours=25)).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "provenance": {
        "host": {"os": "darwin", "release": "test", "arch": "arm64"},
        "playwrightVersion": "1.60.0",
        "source": "package-lock.json + playwright-core/browsers.json",
        "executedTestCount": 4,
        "browsers": [
            {"name": "firefox", "revision": "1", "browserVersion": "1"},
            {"name": "webkit", "revision": "2", "browserVersion": "2"},
        ],
    },
}
json.dump(payload, open(sys.argv[1], "w", encoding="utf-8"))
PY
if env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" "$ROOT/script/nightly-freshness.sh" check > "$tmp/stale.out" 2>&1; then
  echo "FAIL stale evidence passed" >&2
  exit 1
fi
grep -q '^FAIL web-compat-nightly stale ' "$tmp/stale.out"

python3 - "$tmp" "$source_commit" "$wrong_source_commit" <<'PY'
import datetime as dt
import json
import os
import sys

root = sys.argv[1]
source_commit = sys.argv[2]
wrong_source_commit = sys.argv[3]
now = dt.datetime.now(dt.timezone.utc)
base = {
    "commit": source_commit,
    "sourceCommit": source_commit,
    "repo": "beamfall",
    "status": "green",
    "timestamp": now.strftime("%Y-%m-%dT%H:%M:%SZ"),
}
provenance = {
    "host": {"os": "darwin", "release": "test", "arch": "arm64"},
    "playwrightVersion": "1.60.0",
    "source": "package-lock.json + playwright-core/browsers.json",
    "executedTestCount": 4,
    "browsers": [
        {"name": "firefox", "revision": "1", "browserVersion": "1"},
        {"name": "webkit", "revision": "2", "browserVersion": "2"},
    ],
}
cases = {
    "wrong-tier": {**base, "tier": "some-other-tier"},
    "wrong-repo": {**base, "tier": "wrong-repo", "repo": "other"},
    "bad-commit": {**base, "tier": "bad-commit", "commit": ""},
    "future": {
        **base,
        "tier": "future",
        "timestamp": (now + dt.timedelta(hours=1)).strftime("%Y-%m-%dT%H:%M:%SZ"),
    },
    "fabricated": {
        **base,
        "tier": "web-compat-nightly",
        "commit": "f" * 40,
        "provenance": provenance,
    },
    "wrong-source": {
        **base,
        "tier": "web-compat-nightly",
        "commit": wrong_source_commit,
        "provenance": provenance,
    },
    "missing-provenance": {**base, "tier": "web-compat-nightly"},
    "missing-executed": {
        **base,
        "tier": "web-compat-nightly",
        "provenance": {key: value for key, value in provenance.items() if key != "executedTestCount"},
    },
    "zero-executed": {
        **base,
        "tier": "web-compat-nightly",
        "provenance": {**provenance, "executedTestCount": 0},
    },
    "bool-executed": {
        **base,
        "tier": "web-compat-nightly",
        "provenance": {**provenance, "executedTestCount": True},
    },
}
for tier, payload in cases.items():
    with open(os.path.join(root, f"{tier}.json"), "w", encoding="utf-8") as destination:
        json.dump(payload, destination)
PY
expect_check_failure wrong-tier '^FAIL wrong-tier tier=some-other-tier '
expect_check_failure wrong-repo '^FAIL wrong-repo repo=other '
expect_check_failure bad-commit '^FAIL bad-commit commit=missing '
expect_check_failure future '^FAIL future future '
mv "$tmp/fabricated.json" "$tmp/web-compat-nightly.json"
expect_check_failure web-compat-nightly '^FAIL web-compat-nightly commit_not_found='
mv "$tmp/wrong-source.json" "$tmp/web-compat-nightly.json"
expect_check_failure web-compat-nightly '^FAIL web-compat-nightly wrong_source '
mv "$tmp/missing-provenance.json" "$tmp/web-compat-nightly.json"
expect_check_failure web-compat-nightly '^FAIL web-compat-nightly invalid_web_compat_provenance '
for planted in missing-executed zero-executed bool-executed; do
  mv "$tmp/$planted.json" "$tmp/web-compat-nightly.json"
  expect_check_failure web-compat-nightly '^FAIL web-compat-nightly invalid_web_compat_provenance '
done

env RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp" NIGHTLY_FRESHNESS_SOURCE_REPO="$source_repo" "$ROOT/script/nightly-freshness.sh" record --tier head-bound >/dev/null
git -C "$source_repo" commit -q --allow-empty -m advanced-head
expect_check_failure head-bound '^FAIL head-bound stale_source source_commit='

# --- workflow-policy (SECAUDIT-20260817-UI-NIGHTLY-LEAST-PRIVILEGE-1) ---
# The committed UI nightly workflow must satisfy the least-privilege policy.
"$ROOT/script/nightly-freshness.sh" workflow-policy > "$tmp/wp-real.out" 2>&1
grep -q '^PASS workflow-policy ' "$tmp/wp-real.out"

expect_policy_failure() {
  local file="$1"
  shift
  if "$ROOT/script/nightly-freshness.sh" workflow-policy --workflow "$file" > "$tmp/wp.out" 2>&1; then
    echo "FAIL workflow-policy accepted $file" >&2
    exit 1
  fi
  local pattern
  for pattern in "$@"; do
    grep -Fq "$pattern" "$tmp/wp.out" || {
      echo "FAIL workflow-policy on $file missing: $pattern" >&2
      cat "$tmp/wp.out" >&2
      exit 1
    }
  done
}

# Pre-split shape: workflow-level write, credentials persisted into the
# browser job, no isolated publisher. Every clause must be rejected.
cat > "$tmp/wp-legacy.yml" <<'YAML'
name: ui-catalog-nightly
on:
  schedule:
    - cron: "37 6 * * *"
  workflow_dispatch:
permissions:
  contents: write
jobs:
  ui-catalog:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
      - name: browser work
        run: |
          npm ci --no-audit --no-fund
          npx playwright install --with-deps chromium
      - name: File red contract ticket
        if: failure()
        run: script/nightly-freshness.sh red-contract --tier ui-catalog-nightly --repo beamfall
YAML
expect_policy_failure "$tmp/wp-legacy.yml" \
  'workflow-level permissions grant write (contents: write)' \
  'exactly one isolated publisher job may hold write permission, found 0' \
  'job ui-catalog checkout must set persist-credentials: false'

# Job-level write on the dependency/browser job itself must be rejected.
cat > "$tmp/wp-dep-write.yml" <<'YAML'
name: ui-catalog-nightly
on:
  schedule:
    - cron: "37 6 * * *"
permissions:
  contents: read
jobs:
  ui-catalog:
    runs-on: ubuntu-latest
    permissions:
      contents: write
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
        with:
          persist-credentials: false
      - name: browser work
        run: npx playwright install --with-deps chromium
      - name: File red contract ticket
        if: failure()
        run: script/nightly-freshness.sh red-contract --tier ui-catalog-nightly --repo beamfall
YAML
expect_policy_failure "$tmp/wp-dep-write.yml" \
  'publisher job ui-catalog runs dependency/browser work' \
  'publisher job ui-catalog must depend on the read-only job via needs' \
  'no read-only dependency job found'

# A publisher reachable from arbitrary dispatch refs must be rejected.
cat > "$tmp/wp-open-dispatch.yml" <<'YAML'
name: ui-catalog-nightly
on:
  schedule:
    - cron: "37 6 * * *"
  workflow_dispatch:
permissions:
  contents: read
jobs:
  ui-catalog:
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
        with:
          persist-credentials: false
  file-red-ticket:
    needs: ui-catalog
    runs-on: ubuntu-latest
    if: always() && needs.ui-catalog.result == 'failure'
    permissions:
      contents: write
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
        with:
          ref: ${{ github.event.repository.default_branch }}
      - name: File red contract ticket
        run: script/nightly-freshness.sh red-contract --tier ui-catalog-nightly --repo beamfall
YAML
expect_policy_failure "$tmp/wp-open-dispatch.yml" \
  'publisher job file-red-ticket if-guard must be exactly:'

# A test artifact crossing into the publisher must be rejected.
cat > "$tmp/wp-artifact-cross.yml" <<'YAML'
name: ui-catalog-nightly
on:
  schedule:
    - cron: "37 6 * * *"
  workflow_dispatch:
permissions:
  contents: read
jobs:
  ui-catalog:
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
        with:
          persist-credentials: false
  file-red-ticket:
    needs: ui-catalog
    runs-on: ubuntu-latest
    if: always() && needs.ui-catalog.result == 'failure' && (github.event_name == 'schedule' || (github.event_name == 'workflow_dispatch' && github.ref == format('refs/heads/{0}', github.event.repository.default_branch)))
    permissions:
      contents: write
    steps:
      - uses: actions/checkout@93cb6efe18208431cddfb8368fd83d5badbf9bfd # v5
        with:
          ref: ${{ github.event.repository.default_branch }}
      - uses: actions/download-artifact@abcdefabcdefabcdefabcdefabcdefabcdefabcd # v4
        with:
          name: nightly-last-green-ui-catalog-nightly
      - name: File red contract ticket
        run: script/nightly-freshness.sh red-contract --tier ui-catalog-nightly --repo beamfall
YAML
expect_policy_failure "$tmp/wp-artifact-cross.yml" \
  'publisher job file-red-ticket must not download artifacts'

# --- red-contract (CORE-0817) ---
# Must never write to .roadmap/ or invoke roadmap.sh, and with
# NIGHTLY_AUTOTICKET=1 must create a CORE ticket via corvint-tasks.
red_repo="$tmp/red-repo"
trap_bin="$tmp/trap-bin"
mkdir -p "$red_repo/script" "$trap_bin"
cp "$ROOT/script/nightly-freshness.sh" "$red_repo/script/nightly-freshness.sh"
chmod +x "$red_repo/script/nightly-freshness.sh"
cat > "$red_repo/script/roadmap.sh" <<SH
#!/usr/bin/env bash
echo "called \$*" > "$tmp/roadmap-called"
exit 99
SH
chmod +x "$red_repo/script/roadmap.sh"
cp "$red_repo/script/roadmap.sh" "$trap_bin/roadmap.sh"
git init -q -b main "$red_repo"
git -C "$red_repo" config user.name "Nightly Freshness Test"
git -C "$red_repo" config user.email "nightly-freshness@example.invalid"
git -C "$red_repo" add script/nightly-freshness.sh
git -C "$red_repo" commit -q -m init

# Default (NIGHTLY_AUTOTICKET unset): records red evidence, prints triage note,
# writes nothing under .roadmap/, never invokes roadmap.sh.
env -u NIGHTLY_AUTOTICKET PATH="$trap_bin:$PATH" \
  RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp/red-evidence-default" \
  NIGHTLY_FRESHNESS_SOURCE_REPO="$red_repo" \
  "$red_repo/script/nightly-freshness.sh" red-contract --tier ui-catalog-nightly --repo beamfall \
  > "$tmp/red-default.out"
grep -Fq 'Triage red contract-bearing nightly ui-catalog-nightly' "$tmp/red-default.out"
! grep -Fq '.roadmap' "$tmp/red-default.out" || {
  echo "FAIL red-contract default output referenced .roadmap" >&2
  exit 1
}
[ ! -e "$red_repo/.roadmap" ] || { echo "FAIL red-contract wrote $red_repo/.roadmap" >&2; exit 1; }
[ ! -e "$tmp/roadmap-called" ] || { echo "FAIL red-contract invoked roadmap.sh" >&2; exit 1; }
python3 - "$tmp/red-evidence-default/ui-catalog-nightly.json" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
assert data["status"] == "red", data
assert data["tier"] == "ui-catalog-nightly", data
assert data["repo"] == "beamfall", data
PY

# NIGHTLY_AUTOTICKET=1 against a stub corvint-tasks (runs everywhere, including
# clean CI runners where corvint-tasks is absent).
stub_store="$tmp/stub-store"
mkdir -p "$stub_store"
stub_tasks="$tmp/stub-corvint-tasks"
cat > "$stub_tasks" <<'PY'
#!/usr/bin/env python3
import json
import os
import sys

args = sys.argv[1:]
store_dir = os.environ["STUB_TASKS_STORE"]
if args == ["ticket", "create", "--template", "--skeleton"]:
    print(json.dumps({
        "outcome": "OK",
        "items": [{
            "acceptanceCriteria": [],
            "body": "",
            "capabilities": [],
            "dependencies": [],
            "dueDate": None,
            "effects": {"coverage": "INCOMPLETE", "externalUnbounded": False, "resources": [], "touchPaths": []},
            "estimateMinutes": None,
            "executionClass": "AUTONOMOUS",
            "kind": "FEATURE",
            "labels": [],
            "milestone": None,
            "order": "0",
            "owner": None,
            "priority": "P2",
            "requiredGates": [],
            "requirementRefs": [],
            "source": {"kind": "NATIVE", "sourceItemId": None, "sourceQueueId": "queue:core:main", "sourceRevisionSha256": None},
            "supersededBy": None,
            "supersedes": None,
            "title": "",
        }],
    }))
    sys.exit(0)

if args[:2] == ["ticket", "create"] and "--payload-stdin" in args:
    req_idx = args.index("--request-id") + 1
    req_id = args[req_idx]
    assert req_id and len(req_id.encode("utf-8")) <= 64, f"bad request-id: {req_id!r}"
    payload = json.loads(sys.stdin.read())
    assert payload["kind"] == "BUG", payload
    assert payload["priority"] == "P1", payload
    assert payload["labels"] == ["bugs", "nightly", "red-contract"], payload
    assert payload["executionClass"] == "AUTONOMOUS", payload
    assert payload["acceptanceCriteria"], payload
    assert "ui-catalog-nightly" in payload["title"], payload
    assert "ui-catalog-nightly" in payload["body"], payload
    assert ".roadmap" not in payload["body"], payload
    with open(os.path.join(store_dir, "CORE-0001.json"), "w", encoding="utf-8") as fh:
        json.dump({"requestId": req_id, "payload": payload}, fh)
    print(json.dumps({
        "outcome": "OK",
        "items": [{"ticketId": "ticket:core:main:CORE-0001"}],
    }))
    sys.exit(0)

print(json.dumps({"outcome": "ERROR", "codes": ["UNEXPECTED"], "warnings": [f"unexpected args: {args}"]}))
sys.exit(1)
PY
chmod +x "$stub_tasks"

env PATH="$trap_bin:$PATH" \
  NIGHTLY_AUTOTICKET=1 \
  CORVINT_TASKS="$stub_tasks" \
  STUB_TASKS_STORE="$stub_store" \
  RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp/red-evidence-stub" \
  NIGHTLY_FRESHNESS_SOURCE_REPO="$red_repo" \
  "$red_repo/script/nightly-freshness.sh" red-contract --tier ui-catalog-nightly --repo beamfall \
  > "$tmp/red-stub.out"
grep -Fq 'CORE-0001' "$tmp/red-stub.out"
[ -f "$stub_store/CORE-0001.json" ] || { echo "FAIL red-contract stub did not record ticket" >&2; exit 1; }
[ ! -e "$red_repo/.roadmap" ] || { echo "FAIL red-contract stub wrote .roadmap" >&2; exit 1; }
[ ! -e "$tmp/roadmap-called" ] || { echo "FAIL red-contract stub invoked roadmap.sh" >&2; exit 1; }

# NIGHTLY_AUTOTICKET=1 fails closed when corvint-tasks is missing.
if env PATH="$trap_bin:$PATH" \
  NIGHTLY_AUTOTICKET=1 \
  CORVINT_TASKS="$tmp/no-such-corvint-tasks" \
  RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp/red-evidence-fail" \
  NIGHTLY_FRESHNESS_SOURCE_REPO="$red_repo" \
  "$red_repo/script/nightly-freshness.sh" red-contract --tier ui-catalog-nightly --repo beamfall \
  > "$tmp/red-fail.out" 2>&1; then
  echo "FAIL red-contract passed with missing corvint-tasks" >&2
  exit 1
fi
grep -Fq 'FAIL red-contract corvint-tasks binary not found:' "$tmp/red-fail.out"
[ ! -e "$red_repo/.roadmap" ] || { echo "FAIL red-contract fail-closed wrote .roadmap" >&2; exit 1; }
[ ! -e "$tmp/roadmap-called" ] || { echo "FAIL red-contract fail-closed invoked roadmap.sh" >&2; exit 1; }

# NIGHTLY_AUTOTICKET=1 against a real temp corvint-tasks store when available.
if command -v corvint-tasks >/dev/null 2>&1; then
  tasks_repo="$tmp/tasks-repo"
  git init -q -b main "$tasks_repo"
  git -C "$tasks_repo" config user.name "Nightly Freshness Test"
  git -C "$tasks_repo" config user.email "nightly-freshness@example.invalid"
  mkdir -p "$tasks_repo/.taskman"
  cat > "$tasks_repo/.taskman/queue.json" <<'JSON'
{"canonicalWriter":"NATIVE","executionCutover":null,"fixture":true,"foreignAdapterId":null,"importMapSha256":null,"intentBranch":"main","nextSerial":"1","prefix":"CORE","profile":"taskman-queue/0","queueId":"queue:core:main","repositoryAuthorityId":"repo:core","schemaVersion":"0","writeBarrier":{"reason":"NONE","since":null}}
JSON
  cat > "$tasks_repo/.taskman/policy.json" <<'JSON'
{"allowEmptyObligationsKinds":["CHORE"],"budgets":{"lane":{"cacheCreationTokens":"1000000","cacheReadTokens":"100000000","inputTokens":"2000000","outputTokens":"400000","turns":"400","wallClockMinutes":"90"},"requireEnforcedFields":[],"ticketMultiplier":"4"},"capacity":{"classes":[],"maxActiveAttempts":"24","maxWorkersTotal":"16"},"cemRequired":false,"docsLane":{"required":false},"environment":{"allowedEnvKeys":["GOCACHE","GOMODCACHE","GOPATH","GOTOOLCHAIN","HOME","PATH","TMPDIR"]},"externalReviews":[{"authorStages":["implement"],"gateId":"review","purpose":"ROUTING_ONLY","recorderRoles":["OPERATOR","REVIEWER"],"requireReviewerLease":false,"reviewStages":["review"]}],"gates":[{"argv":["true"],"cwd":"WORKTREE","env":["PATH"],"evidence":[],"expected":{"exitCode":"0","reducer":null},"gateId":"gate","inputs":[],"kind":"COMMAND","required":true,"reusable":true,"sharedResource":null,"timeoutSeconds":"60"}],"holderLiveness":{"heartbeatTTLSeconds":"4200"},"integrationRequiredKinds":[],"ocmRequired":false,"policyVersion":"1","profile":"taskman-policy/0","retention":{"evidenceDays":"90"},"retries":{"admissionsPerRevision":"3","gateRerunOnStale":"1","malformedReviewRetry":"1","reconcileAttempts":"3","repairRounds":"2"},"reviewLane":{"required":false},"roles":{},"runtimes":[],"serialFallback":"WHOLE_REPOSITORY"}
JSON
  git -C "$tasks_repo" add .taskman/queue.json .taskman/policy.json
  git -C "$tasks_repo" commit -q -m "init taskman"
  (cd "$tasks_repo" && env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE corvint-tasks init --request-id init-1 >/dev/null)

  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE \
    PATH="$trap_bin:$PATH" \
    NIGHTLY_AUTOTICKET=1 \
    RELEASE_NIGHTLY_EVIDENCE_DIR="$tmp/red-evidence-real" \
    NIGHTLY_FRESHNESS_SOURCE_REPO="$tasks_repo" \
    "$red_repo/script/nightly-freshness.sh" red-contract --tier ui-catalog-nightly --repo beamfall \
    > "$tmp/red-real.out"
  grep -Fq 'CORE-0001' "$tmp/red-real.out"
  [ ! -e "$red_repo/.roadmap" ] || { echo "FAIL red-contract real wrote $red_repo/.roadmap" >&2; exit 1; }
  [ ! -e "$tasks_repo/.roadmap" ] || { echo "FAIL red-contract real wrote $tasks_repo/.roadmap" >&2; exit 1; }
  [ ! -e "$tmp/roadmap-called" ] || { echo "FAIL red-contract real invoked roadmap.sh" >&2; exit 1; }

  (cd "$tasks_repo" && env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE corvint-tasks ticket show CORE-0001) \
    > "$tmp/red-real-ticket.json"
  python3 - "$tmp/red-real-ticket.json" "$tmp/red-evidence-real/ui-catalog-nightly.json" <<'PY'
import json
import sys

res = json.load(open(sys.argv[1], encoding="utf-8"))
assert res["outcome"] == "OK", res
item = res["items"][0]
assert item["ticketId"] == "ticket:core:main:CORE-0001", item
assert item["status"] == "OPEN", item
rec = item["record"]
assert rec["kind"] == "BUG", rec
assert rec["priority"] == "P1", rec
assert rec["labels"] == ["bugs", "nightly", "red-contract"], rec
assert rec["executionClass"] == "AUTONOMOUS", rec
assert "ui-catalog-nightly" in rec["title"], rec
assert "ui-catalog-nightly" in rec["body"], rec
assert ".roadmap" not in rec["body"], rec
assert len(rec["acceptanceCriteria"]) >= 1, rec

evidence = json.load(open(sys.argv[2], encoding="utf-8"))
assert evidence["status"] == "red", evidence
assert evidence["tier"] == "ui-catalog-nightly", evidence
PY
fi

# The local producer of these records (CORE-0539), run with fake tiers.
"$ROOT/script/release-nightlies-local_test.sh"

completed=1
echo "nightly-freshness tests: passed"
