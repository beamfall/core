#!/usr/bin/env bash
# CORE-0057: `script/ui-catalog.sh verify` must pass on the committed render
# catalog and fail on each planted defect: missing baseline, blank root,
# placeholder render, stale source and duplicate state.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP="internal/web/app"
VERIFY="${ROOT}/${APP}/e2e/lib/render-catalog-verify.mjs"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
GOLD="${APP}/e2e/goldens/render-catalog/render-catalog.spec.ts"

fresh() {
  rm -rf "$TMP/root"
  mkdir -p "$TMP/root"
  (cd "$ROOT" && tar -cf - "${APP}/e2e/render-catalog.spec.ts" "${APP}/e2e/lib/render-catalog.mjs" \
    "${APP}/playwright.config.ts" "${APP}/e2e/goldens/render-catalog" "${APP}/e2e/goldens/render-catalog-mobile" \
    "${APP}/e2e/goldens/player-desktop/player.spec.ts" "${APP}/e2e/goldens/player-mobile/player.spec.ts" \
    ui-catalog/manifest.json docs/release/evidence/UIFIX-COREWEB-RENDER-CATALOG-1) | tar -xf - -C "$TMP/root"
}

# png W H: a solid PNG of the given size on stdout.
png() {
  (cd "${ROOT}/${APP}" && node -e '
const { PNG } = require("playwright-core/lib/utilsBundle");
const p = new PNG({ width: +process.argv[1], height: +process.argv[2] });
p.data.fill(0x11);
process.stdout.write(PNG.sync.write(p));' "$1" "$2")
}

# expect_fail NAME PATTERN: verify must exit nonzero and name the defect.
expect_fail() {
  if node "$VERIFY" --root="$TMP/root" >"$TMP/out" 2>&1; then
    echo "FAIL $1: verify passed a planted defect" >&2
    exit 1
  fi
  grep -q -- "$2" "$TMP/out" || { echo "FAIL $1: expected '$2' in:" >&2; cat "$TMP/out" >&2; exit 1; }
  echo "ok $1"
}

fresh
node "$VERIFY" --root="$TMP/root" >/dev/null || { echo "FAIL baseline: committed catalog does not verify" >&2; exit 1; }
echo "ok committed catalog verifies"

fresh; rm "$TMP/root/${GOLD}/browse-populated.png"
expect_fail missing-baseline "missing baseline for browse.populated"

fresh; png 1440 900 >"$TMP/root/${GOLD}/search-results.png"
expect_fail blank-root "search-results.png: blank render"

fresh; png 1 1 >"$TMP/root/${GOLD}/manage-tags.png"
expect_fail placeholder "manage-tags.png: placeholder 1x1"

fresh; echo "// drift" >>"$TMP/root/${APP}/e2e/render-catalog.spec.ts"
expect_fail stale-source "render-catalog.spec.ts: stale source"

fresh; sed -i.bak 's/row("search.empty", /row("search.results", /' "$TMP/root/${APP}/e2e/lib/render-catalog.mjs"
expect_fail duplicate-state "duplicate state search.results"
