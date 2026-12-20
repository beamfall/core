#!/usr/bin/env bash
set -euo pipefail

mode="pr"
paths=()
while test "$#" -gt 0; do
  case "$1" in
    --mode) mode="${2:-}"; shift 2 ;;
    --changed-file) paths+=("${2:-}"); shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

if test "$mode" = nightly; then
  echo "full crash-injection"
  exit 0
fi
test "$mode" = pr || { echo "mode must be pr or nightly" >&2; exit 2; }

if test "${#paths[@]}" -eq 0; then
  echo "none"
  exit 0
fi

for path in "${paths[@]}"; do
  case "$path" in
    go.mod|go.sum|\
    internal/store/migrate/*|\
    internal/store/*backup*|\
    internal/store/sqlite*|\
    internal/store/schema_freeze*|\
    internal/store/migration_snapshot_retention.go|\
    internal/store/encrypted_library_*|\
    internal/backup/*|\
    cmd/beamfall/*backup*|\
    testing/backup-fixtures/*|\
    script/backup-fixtures.sh|\
    tools/gate/backup-restore-*|\
    tools/gate/backup-fixture-*)
      # Non-"none" triggers every corpus in backup-restore-drill.sh; token kept for selector compatibility.
      echo "oldest-supported latest-1 latest"
      exit 0
      ;;
  esac
done
echo "none"
