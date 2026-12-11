#!/usr/bin/env bash
# first-party-builds-real-check.sh — CORE-1892 / CORE-1938: run the real client
# release identity scripts (apple and android), assemble their records with
# `beamfall release build-catalog --assemble`, and prove a Core linked with that
# manifest enrolls and serves every build in it.
#
# Usage: script/first-party-builds-real-check.sh APPLE_CHECKOUT ANDROID_CHECKOUT
# Point both at clean checkouts (an origin/main worktree), since a dirty tree
# changes the identity digest. Run from this repository.
set -euo pipefail

APPLE="${1:?apple checkout}"
ANDROID="${2:?android checkout}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
REC="$WORK/records"
mkdir -p "$REC"

apple() { python3 "$APPLE/script/client_build_identity.py" "$@" >/dev/null; }
android() { python3 "$ANDROID/script/client_build_identity.py" "$@" >/dev/null; }

apple --surface macos-manager --distribution direct --manifest "$REC/first-party-build.macos-manager.json"
for surface in ios-viewer tvos-viewer ipad-manager; do
  apple --surface "$surface" --distribution appStore --manifest "$REC/first-party-build.$surface.json"
done
for app in tv mobile; do
  android --app "$app" --distribution appStore --manifest "$REC/first-party-build.android-$app.json"
done

cd "$ROOT"
go run ./cmd/beamfall release build-catalog --assemble "$REC" >"$WORK/first-party-builds.json"
go run ./cmd/beamfall release build-catalog --manifest "$WORK/first-party-builds.json" >/dev/null
BEAMFALL_REAL_FIRST_PARTY_BUILDS="$WORK/first-party-builds.json" \
  go test ./internal/server -run TestRealClientBuildRecordsEnrollAndPassTheHandshake -count=1
