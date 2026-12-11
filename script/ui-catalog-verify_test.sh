#!/usr/bin/env bash
# Planted-fixture tests for `script/ui-catalog.sh verify` (CORE-0057): the clean catalog
# passes, and each of missing-baseline, blank-root, placeholder, stale-source and
# duplicate-state fails it.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
APP=internal/web/app

fresh_root() {
  local t="$TMP/$1"
  mkdir -p "$t/ui-catalog" "$t/$APP/e2e/lib"
  cp "$ROOT/ui-catalog/manifest.json" "$t/ui-catalog/manifest.json"
  for f in e2e/catalog.spec.ts e2e/lib/catalog-states.ts e2e/lib/ui-fixtures.ts e2e/lib/player-fixture.ts; do
    cp "$ROOT/$APP/$f" "$t/$APP/$f"
  done
  ln -s "$ROOT/$APP/e2e/goldens" "$t/$APP/e2e/goldens"
  printf '%s' "$t"
}

verify() { CATALOG_ROOT="$1" "$ROOT/script/ui-catalog.sh" verify >"$TMP/out" 2>&1; }

expect_fail() {
  local name="$1" root="$2" want="$3"
  if verify "$root"; then
    echo "planted $name passed verify" >&2
    exit 1
  fi
  grep -q "$want" "$TMP/out" || { echo "planted $name failed without '$want':" >&2; cat "$TMP/out" >&2; exit 1; }
}

edit_manifest() { python3 -I - "$1/ui-catalog/manifest.json" "$2" <<'PY'
import json, sys
path, op = sys.argv[1], sys.argv[2]
m = json.load(open(path))
if op == "missing": m[0]["baseline"] += ".gone"
elif op == "blank": m[0]["baseline"] = "blank.png"
elif op == "placeholder": m[0]["note"] = "placeholder image"
elif op == "duplicate": m.append(dict(m[0], id=m[0]["id"] + ".copy"))
elif op == "listed": m[0]["status"] = "listed"
json.dump(m, open(path, "w"))
PY
}

clean="$(fresh_root clean)"
CATALOG_ROOT="$clean" "$ROOT/script/ui-catalog.sh" verify >/dev/null

t="$(fresh_root missing)"; edit_manifest "$t" missing
expect_fail missing-baseline "$t" "missing baseline"

t="$(fresh_root blank)"; edit_manifest "$t" blank
python3 -I - "$t/blank.png" <<'PY'
import struct, sys, zlib
w, h = 1440, 900
def chunk(kind, data):
    return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
row = b"\0" + b"\x0b\x0b\x0b" * w
png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
png += chunk(b"IDAT", zlib.compress(row * h)) + chunk(b"IEND", b"")
open(sys.argv[1], "wb").write(png)
PY
expect_fail blank-root "$t" "blank baseline"

t="$(fresh_root placeholder)"; edit_manifest "$t" placeholder
expect_fail placeholder "$t" "placeholder"

t="$(fresh_root stale)"; printf '\n// drift\n' >>"$t/$APP/e2e/lib/catalog-states.ts"
expect_fail stale-source "$t" "stale driver source"

t="$(fresh_root duplicate)"; edit_manifest "$t" duplicate
expect_fail duplicate-state "$t" "duplicate state"

t="$(fresh_root listed)"; edit_manifest "$t" listed
expect_fail listed-escape "$t" "only captured is allowed"

echo "ui catalog verify tests: passed"
