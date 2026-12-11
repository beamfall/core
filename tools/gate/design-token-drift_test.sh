#!/usr/bin/env bash
# Self-test for design-token-drift.mjs (CORE-1988): a missing design-system sibling skips, a sibling
# that predates the theme catalog fails the step.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cd "$ROOT"

if ! BEAMFALL_DESIGN_SYSTEM_DIR="$TMP/absent" node tools/gate/design-token-drift.mjs >"$TMP/absent.out" 2>&1; then
  echo "an absent design-system sibling must skip, not fail" >&2
  exit 1
fi
grep -q "SKIPPED" "$TMP/absent.out" || {
  echo "an absent sibling should report SKIPPED" >&2
  exit 1
}

mkdir -p "$TMP/stale/tokens/releases"
echo '{}' >"$TMP/stale/tokens/releases/index.json"
if BEAMFALL_DESIGN_SYSTEM_DIR="$TMP/stale" node tools/gate/design-token-drift.mjs >"$TMP/stale.out" 2>&1; then
  echo "a sibling that predates the theme catalog must fail the step" >&2
  exit 1
fi
grep -q "FAILED" "$TMP/stale.out" || {
  echo "a stale sibling should report FAILED" >&2
  exit 1
}
