#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CATALOG_DIR="${ROOT}/tools/ui-catalog"
CACHE_DIR="${BEAMFALL_UI_CATALOG_CACHE_DIR:-${CATALOG_DIR}/node_modules/.cache/beamfall-ui-catalog}"
DEPENDENCY_STAMP="${CACHE_DIR}/dependencies.sha256"
BROWSER_STAMP="${CACHE_DIR}/chromium.sha256"

usage() {
  cat <<'USAGE'
usage: script/ui-catalog.sh capture|record|verify|catalog|catalog-record

Bootstraps the web UI catalog toolchain and runs the requested catalog command.

Commands:
  capture   Capture current UI catalog artifacts and compare against baselines.
  record    Re-bless committed baselines from current renders.
  verify    Statically check the Core Web render catalog (ui-catalog/manifest.json)
            against its goldens and driver sources. Fails on a missing baseline,
            blank or placeholder image, stale driver source, duplicate state, or any
            status other than "captured".
  catalog   Run the production-router Playwright catalog (desktop + mobile) against
            the committed goldens (macOS hosts compare pixels).
  catalog-record
            Re-record the catalog goldens and refresh the manifest's driver hash.
USAGE
}

hash_stream() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum | awk '{print $1}'
    return
  fi
  shasum -a 256 | awk '{print $1}'
}

hash_file() {
  hash_stream <"$1"
}

dependency_fingerprint() {
  {
    hash_file package.json
    hash_file package-lock.json
    node --version
    npm --version
  } | hash_stream
}

expected_playwright_version() {
  node -p "require('./package-lock.json').packages['node_modules/playwright'].version"
}

installed_playwright_version() {
  node -p "require('./node_modules/playwright/package.json').version"
}

playwright_browser_revision() {
  node -e '
    const browsers = require("./node_modules/playwright-core/browsers.json").browsers;
    const chromium = browsers.find(({ name }) => name === "chromium");
    if (!chromium?.revision) process.exit(1);
    process.stdout.write(String(chromium.revision));
  '
}

chromium_executable_path() {
  node -e '
    const { chromium } = require("@playwright/test");
    process.stdout.write(chromium.executablePath());
  '
}

dependencies_valid() {
  local expected installed
  npm ls --all --ignore-scripts --json >/dev/null 2>&1 || return 1
  expected="$(expected_playwright_version)" || return 1
  installed="$(installed_playwright_version)" || return 1
  [[ "$installed" == "$expected" ]] || return 1
  playwright_browser_revision >/dev/null
}

chromium_healthy() {
  local executable version
  executable="$(chromium_executable_path)" || return 1
  [[ -x "$executable" ]] || return 1
  version="$("$executable" --version 2>/dev/null)" || return 1
  [[ "$version" == *Chromium* || "$version" == *Chrome* ]]
}

write_stamp() {
  local path="$1" value="$2" temporary="${1}.tmp.$$"
  mkdir -p "$(dirname "$path")"
  printf '%s\n' "$value" >"$temporary"
  mv "$temporary" "$path"
}

bootstrap_dependencies() {
  local fingerprint
  fingerprint="$(dependency_fingerprint)"
  if [[ -f "$DEPENDENCY_STAMP" ]] &&
    [[ "$(cat "$DEPENDENCY_STAMP")" == "$fingerprint" ]] &&
    dependencies_valid; then
    return
  fi

  if [[ "${BEAMFALL_SKIP_NPM_CI:-0}" != "1" ]]; then
    npm ci --no-audit --no-fund >/dev/null
  elif [[ -f "$DEPENDENCY_STAMP" ]]; then
    echo "UI catalog dependency inputs changed while BEAMFALL_SKIP_NPM_CI=1" >&2
    return 1
  elif ! dependencies_valid; then
    echo "UI catalog dependencies are stale or invalid while BEAMFALL_SKIP_NPM_CI=1" >&2
    return 1
  fi
  dependencies_valid || {
    echo "npm ci did not produce the lockfile-pinned UI catalog dependency tree" >&2
    return 1
  }
  write_stamp "$DEPENDENCY_STAMP" "$fingerprint"
}

browser_fingerprint() {
  {
    dependency_fingerprint
    installed_playwright_version
    playwright_browser_revision
    node -p "process.platform + '/' + process.arch"
  } | hash_stream
}

bootstrap_browser() {
  local fingerprint
  fingerprint="$(browser_fingerprint)"
  if [[ -f "$BROWSER_STAMP" ]] &&
    [[ "$(cat "$BROWSER_STAMP")" == "$fingerprint" ]] &&
    chromium_healthy; then
    return
  fi

  if [[ "${BEAMFALL_SKIP_PLAYWRIGHT_INSTALL:-0}" != "1" ]]; then
    npx --no-install playwright install chromium >/dev/null
  elif [[ -f "$BROWSER_STAMP" ]]; then
    echo "Playwright Chromium inputs changed while BEAMFALL_SKIP_PLAYWRIGHT_INSTALL=1" >&2
    return 1
  elif ! chromium_healthy; then
    echo "Playwright Chromium is missing or corrupt while BEAMFALL_SKIP_PLAYWRIGHT_INSTALL=1" >&2
    return 1
  fi
  chromium_healthy || {
    echo "Playwright Chromium is missing or corrupt after installation" >&2
    return 1
  }
  write_stamp "$BROWSER_STAMP" "$fingerprint"
}


verify_catalog() {
  python3 -I - "${CATALOG_ROOT:-$ROOT}" "${1:-verify}" <<'PY'
import hashlib, json, os, re, struct, sys, zlib

root, mode = sys.argv[1], sys.argv[2]
app = "internal/web/app"
sources = [f"{app}/e2e/catalog.spec.ts", f"{app}/e2e/lib/catalog-states.ts",
           f"{app}/e2e/lib/ui-fixtures.ts", f"{app}/e2e/lib/player-fixture.ts"]
VIEWPORTS = {"desktop": (1440, 900), "mobile": (390, 844)}
PLACEHOLDER = re.compile(r"lorem ipsum|\btodo\b|placeholder image|not implemented|coming soon|\bpending capture", re.I)

def source_hash():
    h = hashlib.sha256()
    for rel in sources:
        with open(os.path.join(root, rel), "rb") as f:
            h.update(rel.encode() + b"\0" + f.read() + b"\0")
    return h.hexdigest()

manifest_path = os.path.join(root, "ui-catalog", "manifest.json")
with open(manifest_path) as f:
    manifest = json.load(f)

if mode == "refresh":
    digest = source_hash()
    for e in manifest:
        e["driverSha256"] = digest
    with open(manifest_path, "w") as f:
        json.dump(manifest, f, indent=2)
        f.write("\n")
    print(f"refreshed driverSha256 {digest[:12]} on {len(manifest)} entries")
    sys.exit(0)

errors = []
digest = source_hash()
seen_ids, seen_states, seen_images = set(), set(), {}
for e in manifest:
    eid = e.get("id", "?")
    if eid in seen_ids:
        errors.append(f"{eid}: duplicate id")
    seen_ids.add(eid)
    state = (e.get("screen"), e.get("state"), e.get("viewport", {}).get("name"))
    if state in seen_states:
        errors.append(f"{eid}: duplicate state {state}")
    seen_states.add(state)
    if e.get("status") != "captured":
        errors.append(f"{eid}: status {e.get('status')!r}; only captured is allowed")
    if e.get("note") or PLACEHOLDER.search(e.get("intent", "")) or PLACEHOLDER.search(e.get("id", "")):
        errors.append(f"{eid}: placeholder note or intent")
    if e.get("driverSha256") != digest:
        errors.append(f"{eid}: stale driver source (run script/ui-catalog.sh catalog-record)")
    vp = VIEWPORTS.get(e.get("viewport", {}).get("name"))
    if vp != (e.get("viewport", {}).get("w"), e.get("viewport", {}).get("h")):
        errors.append(f"{eid}: viewport is not a governed size")
    path = os.path.join(root, e.get("baseline", ""))
    if not os.path.isfile(path):
        errors.append(f"{eid}: missing baseline {e.get('baseline')}")
        continue
    data = open(path, "rb").read()
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        errors.append(f"{eid}: baseline is not a PNG")
        continue
    w, h = struct.unpack(">II", data[16:24])
    if vp and (w, h) != vp:
        errors.append(f"{eid}: baseline is {w}x{h}, want {vp[0]}x{vp[1]}")
    raw, pos = b"", 8
    while pos < len(data):
        n, kind = struct.unpack(">I4s", data[pos:pos + 8])
        if kind == b"IDAT":
            raw += data[pos + 8:pos + 8 + n]
        pos += 12 + n
    pixels = zlib.decompress(raw)
    if len(set(pixels)) < 16 or len(data) < 4096:
        errors.append(f"{eid}: blank baseline")
    digest_png = hashlib.sha256(data).hexdigest()
    if digest_png in seen_images:
        errors.append(f"{eid}: baseline identical to {seen_images[digest_png]} (placeholder)")
    seen_images[digest_png] = eid
for msg in errors:
    print(f"ui-catalog verify: {msg}", file=sys.stderr)
if errors:
    sys.exit(1)
print(f"ui-catalog verify: {len(manifest)} entries ok")
PY
}

run_catalog() {
  local app="${ROOT}/internal/web/app" update="${1:-0}"
  cd "$app"
  if [[ "$update" == "1" ]]; then
    # "changed" rewrites only goldens that fail the comparison (and new ones): headless Chrome leaves
    # sub-pixel rasterisation noise under the tolerance, so rewriting everything is not byte-stable.
    BEAMFALL_UPDATE_WEB_GOLDENS=1 npx --no-install playwright test --update-snapshots=changed \
      --project catalog-desktop --project catalog-mobile --reporter=line
    CATALOG_ROOT="$ROOT" verify_catalog refresh
  else
    npx --no-install playwright test --project catalog-desktop --project catalog-mobile --reporter=line
    verify_catalog verify
  fi
}

if [[ $# -ne 1 ]]; then
  usage >&2
  exit 2
fi

case "$1" in
  capture|record)
    cd "$CATALOG_DIR"
    mkdir -p "$CACHE_DIR"
    bootstrap_dependencies
    bootstrap_browser
    npm run "$1"
    ;;
  verify)
    verify_catalog verify
    ;;
  catalog)
    run_catalog 0
    ;;
  catalog-record)
    run_catalog 1
    ;;
  -h|--help)
    usage
    ;;
  *)
    echo "unknown UI catalog command: $1" >&2
    usage >&2
    exit 2
    ;;
esac
