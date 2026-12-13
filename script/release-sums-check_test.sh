#!/usr/bin/env bash
# Tests script/release-sums-check.sh (CORE-4549).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/script/release-sums-check.sh"
d="$(mktemp -d)"; trap 'rm -rf "$d"' EXIT
echo a >"$d/a.tar.gz"; echo b >"$d/wire-contract.json"
echo m >"$d/release-manifest.json"; echo s >"$d/sbom.spdx.json"
(cd "$d" && shasum -a 256 ./a.tar.gz ./wire-contract.json >SHA256SUMS)
"$CHECK" "$d" || { echo "FAIL: good dist rejected"; exit 1; }
echo c >"$d/extra.tar.gz"
if "$CHECK" "$d" 2>/dev/null; then echo "FAIL: unlisted artifact accepted"; exit 1; fi
rm "$d/extra.tar.gz"; echo tamper >>"$d/a.tar.gz"
if "$CHECK" "$d" 2>/dev/null; then echo "FAIL: tampered artifact accepted"; exit 1; fi
echo "release-sums-check_test: ok"
