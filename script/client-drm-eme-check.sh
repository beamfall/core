#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

workspace_root() {
  local common core
  common="$(git -C "$REPO_ROOT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)"
  if [[ -n "$common" && "$(basename "$common")" == ".git" ]]; then
    core="$(dirname "$common")"
    dirname "$core"
    return
  fi
  dirname "$REPO_ROOT"
}

WORKSPACE_ROOT="${BEAMFALL_WORKSPACE_ROOT:-$(workspace_root)}"

targets=()
allow_missing_repos="${ALLOW_MISSING_NATIVE_REPOS:-0}"
add_default_targets() {
  # Root the embedded web target above src so dependency manifests and locks
  # participate in the same unconditional scan as authored source.
  targets+=("web:core-web:$REPO_ROOT/internal/web/app")
  targets+=("web:beamfall-web:$WORKSPACE_ROOT/beamfall-web")
  # Scan the full Apple repository for both launch surfaces. Shared Sources,
  # Package.resolved, and the Xcode project can enter either binary, so a
  # path-only split would create false negatives at the shared-code boundary.
  targets+=("apple:beamfall-macos:$WORKSPACE_ROOT/beamfall-apple")
  targets+=("apple:beamfall-apple-tv:$WORKSPACE_ROOT/beamfall-apple")
  # The closed tvOS app and BeamfallTV move to beamfall-apple-mobile-tv with
  # CORE-1066 and still link the shared Sources above. Before the split the
  # repo is absent and beamfall-apple holds that code, so absence is a SKIP.
  if [[ -d "$WORKSPACE_ROOT/beamfall-apple-mobile-tv" ]]; then
    targets+=("apple:beamfall-apple-tv-closed:$WORKSPACE_ROOT/beamfall-apple-mobile-tv")
  else
    echo "client-drm-eme-check: SKIP beamfall-apple-tv-closed (missing $WORKSPACE_ROOT/beamfall-apple-mobile-tv)"
  fi
  targets+=("android:beamfall-android-tv:$WORKSPACE_ROOT/beamfall-android")
}
if [[ "$#" -gt 0 ]]; then
  while [[ "$#" -gt 0 ]]; do
    case "$1" in
      --allow-missing-repos)
        allow_missing_repos=1
        shift
        ;;
      --target)
        targets+=("$2")
        shift 2
        ;;
      -h|--help)
        echo "usage: script/client-drm-eme-check.sh [--allow-missing-repos] [--target kind:label:path ...]" >&2
        exit 0
        ;;
      *)
        echo "client-drm-eme-check: unknown option: $1" >&2
        exit 2
        ;;
    esac
  done
  if [[ "${#targets[@]}" -eq 0 ]]; then
    add_default_targets
  fi
else
  add_default_targets
fi

web_re='requestMediaKeySystemAccess|MediaKeySystemAccess|MediaKeys|MediaKeySession|encryptedmedia|encrypted-media|keySystems|emeEnabled|emeController|com[.]widevine|\bwidevine\b|\bplayready\b|\bfairplay\b|com[.]apple[.]fps'
apple_re='AVContentKey|\bFairPlay\b|com[.]apple[.]fps|skd://|\bwidevine\b|\bplayready\b'
android_re='MediaDrm|DrmSession|DrmConfiguration|setDrm|androidx[.]media3[.]exoplayer[.]drm|com[.]google[.]android[.]exoplayer2[.]drm|exoplayer-drm|\bwidevine\b|\bplayready\b|\bclearkey\b|licenseUri|licenseServer'

tracked_files() {
  local root="$1"
  if git -C "$root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    git -C "$root" ls-files -z
  else
    find "$root" -type f -print0
  fi
}

# Most files have no matching marker. Batch the first pass so only files with
# hits need a separate scan for line numbers and exact inert-marker filtering.
matching_files() {
  xargs -0 sh -c '
    pattern=$1
    shift
    [ "$#" -gt 0 ] || exit 0
    rg --files-with-matches --null -i --color never -e "$pattern" -- "$@"
    status=$?
    [ "$status" -le 1 ] || exit "$status"
  ' scan "$1"
}

# Only the inert declarations and assertions below belong in a clean scan.
# Matching the complete line at its specific path keeps surrounding code in scope.
is_inert_marker() {
  local kind="$1" path="$2" line="$3"
  case "$kind:$path" in
    apple:Tests/BeamfallKitTests/NoClientDRMTests.swift)
      case "$line" in
        '/// protection-free media; no FairPlay / content-key session API may be used in'|\
        '/// app or kit sources, and the apps may not declare a FairPlay entitlement.'|\
        '        "AVContentKeySession", "AVContentKeyRecipient", "AVContentKeyRequest",'|\
        '        "AVContentKeyResponse", "FairPlayStreaming", "FairPlay", "Widevine", "PlayReady",')
          return 0 ;;
      esac ;;
    android:app-mobile/src/main/kotlin/com/beamfall/mobile/MultiPartPlayback.kt)
      case "$line" in
        'import androidx.media3.exoplayer.drm.DrmSessionManagerProvider'|\
        '    override fun setDrmSessionManagerProvider(provider: DrmSessionManagerProvider): MediaSource.Factory = this')
          return 0 ;;
      esac ;;
    android:app-mobile/src/test/kotlin/com/beamfall/mobile/MultiPartPlaybackTest.kt)
      case "$line" in
        'import androidx.media3.exoplayer.drm.DrmSessionManagerProvider'|\
        '        override fun setDrmSessionManagerProvider(provider: DrmSessionManagerProvider) = apply { providerSet = true }'|\
        '        assertTrue(factory.setDrmSessionManagerProvider { error("provider must stay unused") } === factory)')
          return 0 ;;
      esac ;;
    android:app-mobile/src/test/kotlin/com/beamfall/mobile/MobileCaptionTracksMediaItemTest.kt)
      [[ "$line" == '            assertEquals(null, configuration.drmConfiguration)' ]] && return 0 ;;
  esac
  return 1
}

scan_target() {
  local kind="$1" label="$2" root="$3" re
  if [[ ! -d "$root" ]]; then
    if [[ "$allow_missing_repos" == "1" ]]; then
      echo "client-drm-eme-check: SKIP $label (missing $root)"
      return 0
    fi
    echo "client-drm-eme-check: FAIL $label missing required client repo at $root" >&2
    return 1
  fi
  case "$kind" in
    web) re="$web_re" ;;
    apple) re="$apple_re" ;;
    android) re="$android_re" ;;
    *) echo "client-drm-eme-check: unknown target kind: $kind" >&2; return 2 ;;
  esac

  local matches
  if ! matches="$(
    tracked_files "$root" |
      while IFS= read -r -d '' file; do
        if [[ "$file" = /* ]]; then
          abs="$file"
          rel="${file#$root/}"
        else
          abs="$root/$file"
          rel="$file"
        fi
        [[ -f "$abs" ]] || continue
        if [[ "$rel" == .git/* || "$rel" == .agent-evidence/* || "$rel" == .claude/* || "$rel" == .dev/* || "$rel" == artifacts/* || "$rel" == docs/* || "$rel" == node_modules/* || "$rel" == dist/* || "$rel" == build/* || "$rel" == .build/* || "$rel" == DerivedData/* || "$rel" == ui-catalog/* || "$rel" == test-results/* || "$rel" == RESULT.md || "$rel" == CONTEXT.md || "$rel" == AGENTS.md || "$rel" == README.md || "$rel" == LICENSE* || "$rel" == hls.min.js ]]; then
          continue
        fi
        if ! { [[ "$kind" == web && ( "$rel" == *.js || "$rel" == *.jsx || "$rel" == *.mjs || "$rel" == *.ts || "$rel" == *.tsx || "$rel" == *.html || "$rel" == *.json || "$rel" == package.json || "$rel" == package-lock.json || "$rel" == vite.config.* || "$rel" == tsconfig*.json ) ]] ||
          [[ "$kind" == apple && ( "$rel" == *.swift || "${rel##*/}" == Package.swift || "${rel##*/}" == Package.resolved || "${rel##*/}" == project.yml || "$rel" == *.pbxproj || "$rel" == *.xcconfig || "$rel" == *.plist || "$rel" == *.entitlements ) ]] ||
          [[ "$kind" == android && ( "$rel" == *.kt || "$rel" == *.kts || "$rel" == *.gradle || "$rel" == *.xml || "$rel" == *.pro || "$rel" == *.toml || "$rel" == *.lockfile || "$rel" == gradle.lockfile || "$rel" == *.properties ) ]]; }; then
          continue
        fi
        printf '%s\0' "$abs"
      done |
      matching_files "$re" |
      while IFS= read -r -d '' abs; do
        rel="${abs#$root/}"
        local hits hit
        if hits="$(rg -n -i --color never -e "$re" -- "$abs")"; then
          :
        elif [[ "$?" -eq 1 ]]; then
          continue
        else
          exit 1
        fi
        while IFS= read -r hit; do
          if ! is_inert_marker "$kind" "$rel" "${hit#*:}"; then
            printf '%s:%s:%s\n' "$label" "$rel" "$hit"
          fi
        done <<<"$hits"
      done
  )"; then
    echo "client-drm-eme-check: FAIL $label could not scan all eligible client files" >&2
    return 1
  fi
  if [[ -n "$matches" ]]; then
    echo "$matches" >&2
    echo "client-drm-eme-check: FAIL $label contains media DRM/EME/CDM markers forbidden by ADR-0112" >&2
    return 1
  fi
  echo "client-drm-eme-check: PASS $label"
}

status=0
for target in "${targets[@]}"; do
  IFS=: read -r kind label root <<<"$target"
  scan_target "$kind" "$label" "$root" || status=1
done
exit "$status"
