#!/usr/bin/env bash
# l10n-add-locale_test.sh — tests script/l10n-add-locale.py on a temp copy (CORE-2105).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
for f in contracts/locales/locales.json internal/l10n/locales.json internal/web/app/src/l10n/locales.json \
         internal/web/app/src/strings/catalog.ts internal/l10n/catalog/en.json; do
  mkdir -p "$T/$(dirname "$f")"; cp "$ROOT/$f" "$T/$f"
done
S="$ROOT/script/l10n-add-locale.py"
python3 "$S" eo --english-name Esperanto --native-name Esperanto --root "$T" >/dev/null
python3 "$S" pt-BR --english-name "Brazilian Portuguese" --native-name "Português (Brasil)" --root "$T" >/dev/null

python3 - "$T" <<'PY' || fail "declaration"
import json, sys
r = sys.argv[1]
d = json.load(open(f"{r}/contracts/locales/locales.json"))
tags = [l["tag"] for l in d["locales"]]
assert tags == ["en", "fr", "de", "es", "pt", "eo", "pt-BR"], tags
assert all(l["status"] == "in-progress" for l in d["locales"] if l["tag"] in ("eo", "pt-BR"))
assert all(l["status"] == "shipped" for l in d["locales"][:5])
PY
for v in internal/l10n/locales.json internal/web/app/src/l10n/locales.json; do
  cmp -s "$T/contracts/locales/locales.json" "$T/$v" || fail "$v is not a byte copy"
done
for tag in eo pt-BR; do
  [ "$(cat "$T/internal/l10n/catalog/$tag.json")" = "{}" ] || fail "$tag server catalog is not empty"
done
cmp -s "$ROOT/internal/l10n/catalog/en.json" "$T/internal/l10n/catalog/en.json" || fail "en catalog changed"
grep -q '^export const eo = {} as const;$' "$T/internal/web/app/src/strings/catalog.ts" || fail "web eo"
grep -q '^export { ptBR as "pt-BR" };$' "$T/internal/web/app/src/strings/catalog.ts" || fail "web pt-BR"
grep -q 'TODO(l10n:eo)' "$T/internal/web/app/src/strings/catalog.ts" || fail "web marker"
# existing catalog content is untouched
head -c "$(wc -c <"$ROOT/internal/web/app/src/strings/catalog.ts")" "$T/internal/web/app/src/strings/catalog.ts" \
  | diff -q - "$ROOT/internal/web/app/src/strings/catalog.ts" >/dev/null || fail "web catalog prefix changed"

before="$(cat "$T/contracts/locales/locales.json")"
if python3 "$S" eo --english-name X --native-name X --root "$T" 2>/dev/null; then fail "duplicate tag accepted"; fi
[ "$before" = "$(cat "$T/contracts/locales/locales.json")" ] || fail "duplicate run wrote files"
if python3 "$S" EO --english-name X --native-name X --root "$T" 2>/dev/null; then fail "bad tag accepted"; fi
echo "l10n-add-locale_test: ok"
