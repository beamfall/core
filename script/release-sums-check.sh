#!/usr/bin/env bash
# Verify a release dist dir: SHA256SUMS must list every published artifact and
# every listed file must match its digest (CORE-4549). The manifest, SBOM and
# provenance are signed/attested separately and are exempt from the listing.
set -euo pipefail
dist="${1:?usage: release-sums-check.sh DIST}"
cd "$dist"
[ -s SHA256SUMS ] || { echo "release-sums-check: SHA256SUMS missing or empty" >&2; exit 1; }
shasum -a 256 -c SHA256SUMS >/dev/null || { echo "release-sums-check: digest mismatch" >&2; exit 1; }
rc=0
while IFS= read -r f; do
  f="${f#./}"
  case "$f" in
    SHA256SUMS|release-manifest.json|sbom.spdx.json|provenance.slsa.json|*.sig) continue ;;
  esac
  if ! awk -v n="$f" '{sub(/^\*/,"",$2); sub(/^\.\//,"",$2); if ($2==n) f=1} END{exit !f}' SHA256SUMS; then
    echo "release-sums-check: $f not listed in SHA256SUMS" >&2; rc=1
  fi
done < <(find . -type f | LC_ALL=C sort)
exit "$rc"
