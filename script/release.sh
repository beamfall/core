#!/usr/bin/env bash
set -euo pipefail

# Keep signing material out of build tools, package scripts and verification.
export -n BEAMFALL_RELEASE_SIGNING_KEY BEAMFALL_RELEASE_MLDSA65_SEED

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Use --prepare-for-attestation on the build host, then --sign-prepared
# on a clean signer with the tagged, pinned CLI and the prepared script/dist.
sign_prepared=false
if [[ ${1:-} == --sign-prepared ]]; then
  sign_prepared=true
  : "${BEAMFALL_RELEASE_SIGNING_KEY:?Missing signing key}"
  : "${BEAMFALL_ATTEST_TOOL:?Set the path to a trusted pinned beamfall executable}"
fi
prepare=false
if [[ ${1:-} == --prepare-for-attestation ]]; then
  prepare=true
  : "${BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY:?Missing release pin}"
fi
pq_ldflag=""
if [[ -n "${BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY:-}" || -n "${BEAMFALL_RELEASE_MLDSA65_SEED:-}" ]]; then
  if [[ ! "${BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY:-}" =~ ^[A-Za-z0-9+/]+=$ || ${#BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY} -ne 2604 || ( $prepare == false && -z "${BEAMFALL_RELEASE_MLDSA65_SEED:-}" ) ]]; then
    echo "Release requires both a base64 ML-DSA-65 public key and signing seed" >&2
    exit 1
  fi
  pq_ldflag="-X github.com/beamfall/core/internal/release.pinnedMLDSA65B64=${BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY}"
fi
DIST="${ROOT}/script/dist"
VERSION="${VERSION:-$(git -C "${ROOT}" describe --tags --always --dirty)}"
CHANNEL="${CHANNEL:-stable}"
COMMIT="$(git -C "${ROOT}" rev-parse HEAD 2>/dev/null || true)"
# Stamp the binary and source offer with the same reproducible UTC date: the
# commit's, or now outside a checkout (the source offer then refuses anyway).
build_epoch="${SOURCE_DATE_EPOCH-$(git -C "${ROOT}" show -s --format=%ct "${COMMIT:-HEAD}" 2>/dev/null || date -u +%s)}"
BUILD_DATE="$(python3 -c 'import sys; from datetime import datetime, timezone; print(datetime.fromtimestamp(int(sys.argv[1]), timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z"))' "${build_epoch}")"
INVOCATION_ID="${INVOCATION_ID:-}"
if [ -z "${INVOCATION_ID}" ] && [ -n "${GITHUB_RUN_ID:-}" ]; then
  INVOCATION_ID="${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY:-beamfall/core}/actions/runs/${GITHUB_RUN_ID}/attempts/${GITHUB_RUN_ATTEMPT:-1}"
fi
SOURCE_OFFER_BASE_URL="${SOURCE_OFFER_BASE_URL:-https://github.com/beamfall/core/releases/download/${VERSION}}"

case "${CHANNEL}" in
  stable|beta) ;;
  *)
    echo "CHANNEL must be stable or beta" >&2
    exit 2
    ;;
esac

# A development-labelled build turns on development-only behaviour such as
# App Attest development receipts (devAttestationAllowed), so a release can
# never carry that label.
case "${VERSION}" in
  development*)
    echo "release version must not use the development label: ${VERSION}" >&2
    exit 2
    ;;
esac

# First-party native build catalog (ADR-0063 build provenance). A release
# without it refuses every native client (the Mac Manager, Viewer and TV apps),
# so a missing manifest is an error, checked before any build work (CORE-1395).
# The manifest is assembled from the client release pipelines' build records
# with `beamfall release build-catalog --assemble` (docs/release/first-party-builds.md).
# BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS=1 opts a local or test build out; a
# signed release cannot.
if [ -n "${FIRST_PARTY_BUILDS:-}" ]; then
  [ -f "${FIRST_PARTY_BUILDS}" ] || { echo "first-party build manifest not found: ${FIRST_PARTY_BUILDS}" >&2; exit 2; }
elif [[ ${BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS:-} == 1 && ( $prepare == true || -n ${BEAMFALL_RELEASE_SIGNING_KEY:-} ) ]]; then
  echo "FIRST_PARTY_BUILDS is required: a signed release cannot opt out with BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS=1" >&2
  exit 2
elif [ "${BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS:-}" = 1 ]; then
  echo "WARNING: FIRST_PARTY_BUILDS unset (allowed by BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS=1): this build carries no first-party native build catalog and refuses every native client (unknown-build)" >&2
else
  echo "FIRST_PARTY_BUILDS is required: a release without the first-party native build catalog refuses every native client (unknown-build). Point it at the release's beamfall.first-party-builds/v1 manifest, or set BEAMFALL_ALLOW_NO_FIRST_PARTY_BUILDS=1 for a local build." >&2
  exit 2
fi

if [[ $sign_prepared == false && ( -n ${BEAMFALL_RELEASE_SIGNING_KEY:-} || -n ${BEAMFALL_RELEASE_MLDSA65_SEED:-} ) ]]; then
  echo "Build without credentials using --prepare-for-attestation, then use --sign-prepared on a clean signer" >&2
  exit 2
fi

if [[ $prepare == true || -n ${BEAMFALL_RELEASE_SIGNING_KEY:-} ]]; then
  [ -n "${INVOCATION_ID}" ] || { echo "signed releases require INVOCATION_ID" >&2; exit 2; }
  [ -n "${RELEASE_GATE_EVIDENCE_ARCHIVE:-}" ] || { echo "signed releases require RELEASE_GATE_EVIDENCE_ARCHIVE" >&2; exit 2; }
  [ -f "${RELEASE_GATE_EVIDENCE_ARCHIVE}" ] || { echo "release evidence archive not found: ${RELEASE_GATE_EVIDENCE_ARCHIVE}" >&2; exit 2; }
  case "${RELEASE_GATE_EVIDENCE_ARCHIVE}" in
    "${DIST}"/*) echo "release evidence archive must be outside ${DIST}" >&2; exit 2 ;;
  esac
  tag_commit="$(git -C "${ROOT}" rev-list -n 1 "${VERSION}" 2>/dev/null || true)"
  [ -n "${tag_commit}" ] || { echo "signed release version is not a git ref: ${VERSION}" >&2; exit 2; }
  [ "${tag_commit}" = "${COMMIT}" ] || { echo "release tag ${VERSION} does not resolve to commit ${COMMIT}" >&2; exit 2; }
  [ -z "$(git -C "${ROOT}" status --porcelain --untracked-files=normal)" ] || { echo "signed releases require a clean worktree" >&2; exit 2; }
  # Open the archive that will ship and make it say it binds this commit: a
  # malformed, failed or stale packet must not be signed (CORE-4216).
  "${ROOT}/script/release-gate-evidence.sh" verify-archive "${RELEASE_GATE_EVIDENCE_ARCHIVE}" --expect-commit "${COMMIT}" || { echo "release evidence archive failed verification; refusing to sign" >&2; exit 2; }
fi

if [[ $sign_prepared == true ]]; then
  cmp "${RELEASE_GATE_EVIDENCE_ARCHIVE}" "${DIST}/release-gate-evidence.tar.gz"
  python3 "${ROOT}/script/source-artifact.py" check "${DIST}" --expect-release "${COMMIT}" "${VERSION}" "${CHANNEL}" "${BUILD_DATE}"
  "${ROOT}/script/release-sums-check.sh" "${DIST}"
  TOOL="${BEAMFALL_ATTEST_TOOL}"
else
# Launch artifact matrix. Windows is
# intentionally absent: internal/store still uses unguarded unix syscalls
# (syscall.Statfs_t, O_NOFOLLOW), so windows/* does not compile — it is deferred
# until those call sites are platform-split, not silently shipped broken.
targets=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
)

rm -rf "${DIST}"
mkdir -p "${DIST}"

npm --prefix "${ROOT}/internal/web/app" run build

# First-party native build catalog (ADR-0063 build provenance). FIRST_PARTY_BUILDS
# names a beamfall.first-party-builds/v1 manifest of the native client builds this
# release ships with; it is validated and linked into the binary so a production
# server knows those builds at boot. Without it the server knows only its own
# embedded web UI and refuses every native client as an unknown build.
first_party_ldflag=""
if [ -n "${FIRST_PARTY_BUILDS:-}" ]; then
  first_party_catalog="$(cd "${ROOT}" && go run ./cmd/beamfall release build-catalog --manifest "${FIRST_PARTY_BUILDS}")"
  first_party_ldflag=" -X github.com/beamfall/core/internal/capabilities.FirstPartyBuildManifest=${first_party_catalog}"
fi

# Podcast Index keys are per-operator only (CORE-4266, PI ToS v1.1 4.2.1):
# a release bundles none, and the server never resolves a bundled one.
bundled_credentials="${BEAMFALL_BUNDLED_CREDENTIALS:-}"

for target in "${targets[@]}"; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  name="beamfall-core_${VERSION}_${CHANNEL}_${GOOS}_${GOARCH}"
  work="${DIST}/${name}"
  offer_url="${SOURCE_OFFER_BASE_URL%/}/${name}.source.json"
  mkdir -p "${work}"

  # BEAMFALL_BUNDLED_CREDENTIALS (ref=value,...) carries Beamfall's own
  # metadata project keys (never a Podcast Index key) into official
  # builds (internal/app.BundledCredentials); unset, the build ships none and
  # owners register their own.
  # An explicit empty -tags overrides any tags inherited through GOFLAGS,
  # so development-only fixtures (beamfall_dev_live) never reach a release.
  CGO_ENABLED=0 GOOS="${GOOS}" GOARCH="${GOARCH}" \
    go build -tags= -trimpath \
      -ldflags="-s -w ${pq_ldflag} -X github.com/beamfall/core/internal/capabilities.ReleaseVersion=${VERSION} -X github.com/beamfall/core/internal/capabilities.ReleaseBuildDate=${BUILD_DATE} -X github.com/beamfall/core/internal/capabilities.SourceOfferURL=${offer_url}${first_party_ldflag} -X github.com/beamfall/core/internal/app.BundledCredentials=${bundled_credentials}" \
      -o "${work}/beamfall" ./cmd/beamfall

  python3 "${ROOT}/script/source-artifact.py" write \
    --root "${ROOT}" \
    --binary "${work}/beamfall" \
    --out "${work}/source.json" \
    --variant "${name}" \
    --version "${VERSION}" \
    --channel "${CHANNEL}" \
    --git-tag "${VERSION}" \
    --git-commit "${COMMIT}" \
    --build-date "${BUILD_DATE}" \
    --goos "${GOOS}" \
    --goarch "${GOARCH}" \
    --offer-url "${offer_url}"
  cp "${work}/source.json" "${DIST}/${name}.source.json"

  cp "${ROOT}/LICENSE" "${work}/LICENSE"
  # Third-party notices and the licenses they cite (NOTICE entry 26).
  cp "${ROOT}/NOTICE" "${work}/NOTICE"
  mkdir -p "${work}/licenses"
  cp "${ROOT}/internal/scan/jpeglattice/LICENSE" "${work}/licenses/go-image-jpeg.LICENSE"
  {
    echo "Beamfall Core ${VERSION} (${CHANNEL})"
    echo
    echo "Run:"
    echo "  ./beamfall serve --data-dir /path/to/data"
  } >"${work}/README.txt"

  tar -C "${DIST}" -czf "${DIST}/${name}.tar.gz" "${name}"
  rm -rf "${work}"
done

python3 "${ROOT}/script/source-artifact.py" check "${DIST}" --expect-release "${COMMIT}" "${VERSION}" "${CHANNEL}" "${BUILD_DATE}"

go run ./tools/wire-contract --version "${VERSION}" >"${DIST}/wire-contract.json"
if [ -n "${RELEASE_GATE_EVIDENCE_ARCHIVE:-}" ]; then
  cp "${RELEASE_GATE_EVIDENCE_ARCHIVE}" "${DIST}/release-gate-evidence.tar.gz"
fi

# SHA256SUMS covers every published artifact (archives, source records, wire
# contract, gate evidence); the signed manifest, SBOM and provenance written by
# `release attest` below are covered by the manifest instead (CORE-4549).
(
  cd "${DIST}"
  shasum -a 256 ./*.tar.gz ./*.source.json ./wire-contract.json >SHA256SUMS
)

echo "release archives written to ${DIST}"

if [[ $prepare == true ]]; then
  exit 0
fi

# Supply-chain attestation (PANEL-11, ADR-0013 §A): sign the release manifest and
# emit an SBOM + SLSA provenance alongside the archives. Fail-closed — without a
# signing key the release is refused, never silently produced unsigned.
#   BEAMFALL_RELEASE_SIGNING_KEY  base64 ed25519 32-byte seed (CI secret)
#   RELEASE_ALLOW_UNSIGNED=1      dev-only escape: emit an unsigned manifest that
#                                 `beamfall release verify` will reject
TOOL="${TMPDIR:-/tmp}/beamfall-attest-tool.$$"
trap 'rm -f "${TOOL}"' EXIT
CGO_ENABLED=0 go build -ldflags="${pq_ldflag}" -o "${TOOL}" ./cmd/beamfall
fi

attest_args=(
  release attest
  --dist "${DIST}"
  --version "${VERSION}"
  --channel "${CHANNEL}"
  --timestamp "${BUILD_DATE}"
)
if [ -n "${COMMIT}" ]; then
  attest_args+=(--commit "${COMMIT}")
fi
if [ -n "${INVOCATION_ID}" ]; then
  attest_args+=(--invocation-id "${INVOCATION_ID}")
fi

if [ -z "${BEAMFALL_RELEASE_SIGNING_KEY:-}" ]; then
  if [ "${RELEASE_ALLOW_UNSIGNED:-0}" = "1" ]; then
    echo "WARNING: BEAMFALL_RELEASE_SIGNING_KEY unset and RELEASE_ALLOW_UNSIGNED=1 — producing an UNSIGNED dev release" >&2
    attest_args+=(--allow-unsigned)
  else
    echo "ERROR: BEAMFALL_RELEASE_SIGNING_KEY is unset — refusing to produce a release without a signature." >&2
    echo "       Use --prepare-for-attestation, or RELEASE_ALLOW_UNSIGNED=1 for an explicit local dev build." >&2
    exit 3
  fi
fi

BEAMFALL_RELEASE_SIGNING_KEY="${BEAMFALL_RELEASE_SIGNING_KEY:-}" \
  BEAMFALL_RELEASE_MLDSA65_SEED="${BEAMFALL_RELEASE_MLDSA65_SEED:-}" \
  "${TOOL}" "${attest_args[@]}"

# Self-verify when signed (a signed release must verify against the pinned key).
if [ -n "${BEAMFALL_RELEASE_SIGNING_KEY:-}" ]; then
  "${TOOL}" release verify --dist "${DIST}"
fi

"${ROOT}/script/release-sums-check.sh" "${DIST}"

echo "release artifacts (archives + SHA256SUMS + signed manifest/sbom/provenance/wire/evidence) written to ${DIST}"
