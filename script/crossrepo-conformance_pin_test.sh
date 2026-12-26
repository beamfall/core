#!/usr/bin/env bash
set -euo pipefail
# The clean-checkout canary exports ALLOW_MISSING_NATIVE_REPOS=1 for the whole gate; the
# cases below start strict and set the waiver only where they test it (CORE-4787).
unset ALLOW_MISSING_NATIVE_REPOS GATE_MODE GITHUB_WORKFLOW
CASE_ENV=()

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Two steps: `cd ""` after a failed mktemp stays here, and the trap would delete the checkout.
TMP="$(mktemp -d "${TMPDIR:-/tmp}/beamfall-crossrepo-pin-test.XXXXXX")"
TMP="$(cd "${TMP:?}" && pwd -P)"
trap 'rm -rf "$TMP"' EXIT INT TERM

commit_all() {
  local repo="$1" message="$2"
  git -C "$repo" add .
  git -C "$repo" \
    -c commit.gpgsign=false \
    -c user.name='Beamfall Test' \
    -c user.email=test@beamfall.invalid \
    commit -qm "$message"
}

CONSUMER="$TMP/consumer"
mkdir -p "$CONSUMER/test/core-wire" "$CONSUMER/script" "$CONSUMER/vitest-fixture"
git -C "$CONSUMER" init -q
printf '%s\n' '// pin-resolution fixture' >"$CONSUMER/test/coreWireContract.test.ts"
printf '%s\n' \
  '{"schemaVersion":1,"artifact":"internal/conformance/wire-contract-v1.0.0.json","artifactVersion":"1.0.0"}' \
  >"$CONSUMER/test/core-wire/client-core-wire.generated.json"
printf '%s\n' '#!/usr/bin/env bash' 'echo "wire-drift-red: OK (fixture)"' \
  >"$CONSUMER/script/wire-drift-red.sh"
chmod +x "$CONSUMER/script/wire-drift-red.sh"
printf '%s\n' \
  '{"name":"consumer-fixture","version":"1.0.0","private":true,"devDependencies":{"vitest":"file:vitest-fixture"}}' \
  >"$CONSUMER/package.json"
printf '%s\n' \
  '{"name":"vitest","version":"0.0.0","bin":{"vitest":"vitest.sh"}}' \
  >"$CONSUMER/vitest-fixture/package.json"
printf '%s\n' '#!/usr/bin/env bash' 'echo "vitest fixture: OK"' \
  >"$CONSUMER/vitest-fixture/vitest.sh"
chmod +x "$CONSUMER/vitest-fixture/vitest.sh"
(
  cd "$CONSUMER"
  npm install --package-lock-only --ignore-scripts --no-audit --no-fund >/dev/null
)
commit_all "$CONSUMER" consumer
CONSUMER_SHA="$(git -C "$CONSUMER" rev-parse HEAD)"

RUNNER="$TMP/runner"
mkdir -p "$RUNNER/contracts" "$RUNNER/script" "$RUNNER/testing/release-gates"
git -C "$RUNNER" init -q
cp "$ROOT/script/crossrepo-conformance.sh" "$RUNNER/script/"
chmod +x "$RUNNER/script/crossrepo-conformance.sh"
printf '%s\n' \
  '{"schemaVersion":1,"boundaries":[{"boundary":"client-core-wire","consumers":["beamfall-web"]}]}' \
  >"$RUNNER/contracts/registry.json"
printf '%s\n' '# repo\tsource\tgate\tcontract_bearing\tpin' \
  >"$RUNNER/testing/release-gates/gate-commands.tsv"
commit_all "$RUNNER" pin-absent

# Consumer pins live in the private workspace registry, not core's (CORE-0902).
WORKSPACE="$TMP/workspace"
mkdir -p "$WORKSPACE/contracts"
printf '%s\n' \
  '{"schemaVersion":1,"boundaries":[{"id":"client-core-wire","consumers":[{"repo":"beamfall-web","pinnedVersion":"1.0.0"}]}]}' \
  >"$WORKSPACE/contracts/registry.json"
CASE_WORKSPACE="$WORKSPACE"

CASE_STATUS=0
CASE_LOG=""
CASE_CONSUMER_SOURCE="$CONSUMER"
DEFAULT_CONSUMER_URL="https://github.com/beamfall/web.git"
run_case() {
  local name="$1"
  local run_tmp="$TMP/run-$name"
  CASE_LOG="$TMP/$name.log"
  mkdir "$run_tmp"
  local workspace_env=(-u BEAMFALL_WORKSPACE_ROOT)
  [[ -z "$CASE_WORKSPACE" ]] || workspace_env+=("BEAMFALL_WORKSPACE_ROOT=$CASE_WORKSPACE")
  # With no explicit source, rewrite the default remote to the local fixture so
  # the fallback is observable without the network.
  local source_env=(-u BEAMFALL_CROSSREPO_CONSUMER_SOURCE
    GIT_CONFIG_COUNT=1 "GIT_CONFIG_KEY_0=url.$CONSUMER.insteadOf" "GIT_CONFIG_VALUE_0=$DEFAULT_CONSUMER_URL")
  [[ -z "$CASE_CONSUMER_SOURCE" ]] || source_env=("BEAMFALL_CROSSREPO_CONSUMER_SOURCE=$CASE_CONSUMER_SOURCE")
  set +e
  env "${workspace_env[@]}" "${source_env[@]}" ${CASE_ENV[@]+"${CASE_ENV[@]}"} \
    BEAMFALL_CROSSREPO_RUNNER_SUPERVISED=1 \
    BEAMFALL_CROSSREPO_FIXTURE_SUPERVISED=1 \
    BEAMFALL_CROSSREPO_TMP="$run_tmp" \
    BEAMFALL_CROSSREPO_PRODUCER_SOURCE="$RUNNER" \
    "$RUNNER/script/crossrepo-conformance.sh" >"$CASE_LOG" 2>&1
  CASE_STATUS=$?
  set -e
}

fail_case() {
  cat "$CASE_LOG" >&2
  echo "crossrepo-conformance_pin_test: $1" >&2
  exit 1
}

CASE_WORKSPACE=""
run_case no-workspace
[[ "$CASE_STATUS" -ne 0 ]] \
  || fail_case "missing workspace registry did not fail closed"
grep -F "workspace contract registry unresolved: set BEAMFALL_WORKSPACE_ROOT" "$CASE_LOG" >/dev/null \
  || fail_case "missing-workspace diagnostic not found"

# CORE-4787: the core-only waiver skips only the absent workspace, and never in release mode.
CASE_ENV=(ALLOW_MISSING_NATIVE_REPOS=1)
run_case no-workspace-waived
[[ "$CASE_STATUS" -eq 0 ]] \
  || fail_case "ALLOW_MISSING_NATIVE_REPOS=1 did not waive the absent workspace"
grep -F "SKIP crossrepo-conformance: no workspace registry" "$CASE_LOG" >/dev/null \
  || fail_case "waived missing-workspace SKIP not found"
CASE_ENV=(ALLOW_MISSING_NATIVE_REPOS=1 GATE_MODE=release)
run_case no-workspace-waived-release
[[ "$CASE_STATUS" -ne 0 ]] \
  || fail_case "release mode accepted the missing-workspace waiver"
grep -F "release mode cannot waive a missing workspace registry" "$CASE_LOG" >/dev/null \
  || fail_case "release-mode waiver refusal not found"
# A workspace that is found is still checked under the waiver.
CASE_ENV=(ALLOW_MISSING_NATIVE_REPOS=1)

CASE_WORKSPACE="$TMP"
run_case workspace-without-registry
[[ "$CASE_STATUS" -ne 0 ]] \
  || fail_case "workspace root without a registry did not fail closed"
grep -F "workspace contract registry missing: $TMP/contracts/registry.json" "$CASE_LOG" >/dev/null \
  || fail_case "missing-registry diagnostic not found"

CASE_WORKSPACE="$WORKSPACE"
run_case absent
[[ "$CASE_STATUS" -ne 0 ]] \
  || fail_case "missing committed consumer pin did not fail closed"
grep -F "committed consumer pin missing" "$CASE_LOG" >/dev/null \
  || fail_case "missing-pin diagnostic not found"

printf '%s\n' \
  '# repo\tsource\tgate\tcontract_bearing\tpin' \
  $'beamfall-web\t../beamfall-web\tmake gate\tyes\tffffffffffffffffffffffffffffffffffffffff' \
  >"$RUNNER/testing/release-gates/gate-commands.tsv"
commit_all "$RUNNER" pin-unresolvable
run_case unresolvable
[[ "$CASE_STATUS" -ne 0 ]] \
  || fail_case "unresolvable committed consumer pin did not fail closed"
grep -F "consumer pin unresolvable" "$CASE_LOG" >/dev/null \
  || fail_case "unresolvable-pin diagnostic not found"

printf '%s\n' \
  '# repo\tsource\tgate\tcontract_bearing\tpin' \
  $'beamfall-web\t../beamfall-web\tmake gate\tyes\t'"$CONSUMER_SHA" \
  >"$RUNNER/testing/release-gates/gate-commands.tsv"
commit_all "$RUNNER" pin-resolvable
run_case resolvable
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "resolvable committed consumer pin failed"
grep -F \
  "RESOLVE consumer repo=beamfall-web pinned_sha=$CONSUMER_SHA resolved_sha=$CONSUMER_SHA note=branch-main" \
  "$CASE_LOG" >/dev/null \
  || fail_case "resolved consumer SHA was not reported"

# corvint-tasks `gate run` strips BEAMFALL_WORKSPACE_ROOT and may run from a
# linked worktree outside the workspace; the registry still resolves through
# the main checkout's git common dir (CORE-1473).
mkdir -p "$WORKSPACE/beamfall"
printf '%s\n' '{"schemaVersion":1}' >"$WORKSPACE/workspace-repos.json"
git clone -q "$RUNNER" "$WORKSPACE/beamfall/core"
git -C "$WORKSPACE/beamfall/core" worktree add -q --detach "$TMP/outside/core-wt"
RUNNER="$TMP/outside/core-wt"
CASE_WORKSPACE=""
run_case linked-worktree
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "linked worktree outside the workspace failed"
grep -F "REGISTRY workspace path=$WORKSPACE/contracts/registry.json" "$CASE_LOG" >/dev/null \
  || fail_case "linked worktree did not resolve the workspace registry via the git common dir"

# A discovered workspace that is its own checkout must carry origin/main's registry: the
# shared checkout goes stale, and two core gates once failed on a pin origin had already
# moved (CORE-1597). An explicit BEAMFALL_WORKSPACE_ROOT is trusted as given.
git -C "$WORKSPACE" init -q
git -C "$WORKSPACE" add contracts/registry.json workspace-repos.json
git -C "$WORKSPACE" -c commit.gpgsign=false -c user.name='Beamfall Test' \
  -c user.email=test@beamfall.invalid commit -qm workspace
git -C "$WORKSPACE" update-ref refs/remotes/origin/main HEAD
run_case workspace-checkout-current
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "workspace checkout matching origin/main failed"
grep -F "REGISTRY workspace path=$WORKSPACE/contracts/registry.json" "$CASE_LOG" >/dev/null \
  || fail_case "discovered workspace registry was not checked"
printf '%s\n' \
  '{"schemaVersion":1, "boundaries":[{"id":"client-core-wire","consumers":[{"repo":"beamfall-web","pinnedVersion":"1.0.0"}]}]}' \
  >"$WORKSPACE/contracts/registry.json"
run_case workspace-checkout-stale
[[ "$CASE_STATUS" -ne 0 ]] || fail_case "workspace registry differing from origin/main did not fail closed"
grep -F "workspace contract registry is not origin/main: $WORKSPACE/contracts/registry.json" "$CASE_LOG" >/dev/null \
  || fail_case "stale workspace registry diagnostic not found"
CASE_WORKSPACE="$WORKSPACE"
run_case workspace-checkout-explicit
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "explicit BEAMFALL_WORKSPACE_ROOT was not trusted as given"
grep -F "REGISTRY workspace path=$WORKSPACE/contracts/registry.json" "$CASE_LOG" >/dev/null \
  || fail_case "explicit workspace registry was not checked"
CASE_WORKSPACE=""
git -C "$WORKSPACE" checkout -q -- contracts/registry.json

# A workspace sibling holding the pin is cloned locally instead of the remote;
# one without it falls back to the default remote; an explicit source wins
# (CORE-1550).
CASE_CONSUMER_SOURCE=""
git init -q "$WORKSPACE/beamfall-web"
run_case sibling-without-pin
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "sibling without the pin did not fall back to the default remote"
grep -F "CHECKOUT consumer sha=$CONSUMER_SHA source=$DEFAULT_CONSUMER_URL" "$CASE_LOG" >/dev/null \
  || fail_case "sibling without the pin was used as the consumer source"

rm -rf "$WORKSPACE/beamfall-web"
git clone -q "$CONSUMER" "$WORKSPACE/beamfall-web"
run_case sibling-with-pin
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "sibling holding the pin failed"
grep -F "CHECKOUT consumer sha=$CONSUMER_SHA source=$WORKSPACE/beamfall-web" "$CASE_LOG" >/dev/null \
  || fail_case "sibling holding the pin was not used as the consumer source"

CASE_CONSUMER_SOURCE="$CONSUMER"
run_case explicit-source
[[ "$CASE_STATUS" -eq 0 ]] || fail_case "explicit consumer source failed"
grep -F "CHECKOUT consumer sha=$CONSUMER_SHA source=$CONSUMER" "$CASE_LOG" >/dev/null \
  || fail_case "explicit consumer source did not win over the workspace sibling"

echo "crossrepo-conformance_pin_test: OK (no-workspace/missing-registry/missing/unresolvable RED; exact pin resolved $CONSUMER_SHA against the workspace registry, also from a linked worktree outside it; a discovered workspace registry off origin/main RED; workspace sibling used only when it holds the pin)"
