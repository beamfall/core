#!/usr/bin/env bash
# ADR-0024 / invariant #7 AGPL firewall gate.
#
# Commerce, account, and entitlement implementation belongs in proprietary
# cloud/client repos, never in the AGPL server. This scans production source
# and config for boundary-crossing symbols while allowing Core's existing
# non-commerce uses such as media-credit "billing" order metadata.
set -euo pipefail

ROOT="${BEAMFALL_GATE_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"
cd "$ROOT"

fail=0

emit() {
  # emit <file> <line> <text>
  echo "AGPL forbidden symbol: $1:$2 - $3" >&2
  fail=1
}

is_scanned_file() {
  case "$1" in
    cmd/*|internal/*|packaging/*|Dockerfile|Makefile) ;;
    *) return 1 ;;
  esac

  case "$1" in
    internal/store/migrate/*) return 1 ;;
    internal/web/app-dist/*) return 1 ;;
    internal/web/app/node_modules/*) return 1 ;;
    *_test.go|*.test.ts|*.test.tsx|*.test.mjs|*.spec.ts|*.spec.tsx) return 1 ;;
    */package-lock.json|*/package.json) return 1 ;;
  esac

  case "$1" in
    *.go|*.ts|*.tsx|*.js|*.mjs|*.sh|*.yml|*.yaml|*.toml|*.json|Dockerfile|Makefile) return 0 ;;
    *) return 1 ;;
  esac
}

strip_line_comments() {
  # Good enough for a grep gate: comments may mention the boundary, but live
  # identifiers and string literals should not.
  sed -E 's://.*$::; s:#.*$::'
}

allowed_match() {
  local file="$1" line="$2"

  # Plugin repos (beamfall-plugin-*) are separate Go modules in sibling
  # workspace dirs and are not tracked by this repo's git ls-files, so they are
  # out of scope for this gate. If they are ever brought in-scope, re-add
  # allow-exceptions for media-credit billing metadata (Attributes: "billing"
  # in plugin bundle.go files).
  #
  # The web cast view reads a credit's plugin-declared "billing" attribute, the
  # cast order position (CORE-2503). Only that one file may name it, and only on
  # these exact lines, compared whole after trimming indentation: no pattern,
  # substring or subprocess decides it, so nothing can fail open (CORE-2551).
  #
  # The Plex import fixture recreates Plex's own settings table, whose
  # per-account watch-state column Plex names account_id: a foreign schema
  # spelling, not Beamfall account code (CORE-2681). Only that one line passes.
  local trimmed="${line#"${line%%[![:space:]]*}"}"
  case "$file" in
    internal/web/app/src/areas/viewer/lib/people.ts)
      case "$trimmed" in
        'const cast = attribute(credit, "character") !== "" || attribute(credit, "billing") !== "";') return 0 ;;
        'billing: _billing,') return 0 ;;
      esac ;;
    internal/store/foreignimport/foreignimporttest/foreignimporttest.go)
      # shellcheck disable=SC2016 # the backquotes are the fixture's Go string, not shell.
      case "$trimmed" in
        '`CREATE TABLE metadata_item_settings (id INTEGER PRIMARY KEY, account_id INTEGER, guid TEXT, view_offset INTEGER, view_count INTEGER, last_viewed_at INTEGER, rating REAL)`,') return 0 ;;
      esac ;;
  esac
  return 1
}

# tracked_files [pathspec] lists tracked files in a stable order, or exits the
# gate when git cannot list them.
tracked_files() {
  git ls-files -- "$@" | LC_ALL=C sort || {
    echo "AGPL forbidden-symbol gate: cannot list tracked files" >&2
    exit 1
  }
}

cannot_scan() {
  echo "AGPL forbidden-symbol gate: cannot scan $1" >&2
  fail=1
}

# inspect <file> returns 0 for a regular file to scan, 1 for a path to skip (a
# non-regular entry, or one deleted from the worktree), and 2 when a parent
# directory cannot be searched, so the file's state is unknown.
inspect() {
  local dir
  [[ -f "$1" ]] && return 0
  [[ -e "$1" || -L "$1" ]] && return 1
  dir="$(dirname -- "$1")"
  while [[ "$dir" != "." && ! -d "$dir" ]]; do dir="$(dirname -- "$dir")"; done
  [[ -x "$dir" ]] && return 1
  return 2
}

pattern='(entitlement|stripe|premium|payment[-_ ]source|purchase[-_ ]state|beamfall[-_ ]account|account[-_ ](service|portal|deletion|identity|ledger|token|id)|Account(Service|Portal|Ledger|Token|ID|Id)|billing|billing[-_ ](portal|system|service|ledger|provider|integration|webhook)|checkout[-_ ](entry|flow|session|portal)|web[-_ ]checkout|license[-_ ]key|licensed[-_ ]feature|licensing[-_ ](code|logic)|license[-_ ]check)'

# Prefix each line with numeric file and line indexes only. A path can
# itself contain a forbidden word or comment delimiter. Terminate each file
# separately so a missing final newline never hides the next file.
number_sources() {
  python3 -c '
import os
import re
import sys

# The symbol ERE uses only literals, alternation, groups and [-_ ].
# On ASCII lines a match in a comment-stripped prefix also occurs in
# the raw line. Fall back to grep for other syntax or non-ASCII bytes.
mode, pattern = sys.argv[1:]
simple = re.fullmatch(r"(?:[a-zA-Z()|]|\[-_ \])+", pattern)
symbols = re.compile(pattern.lower().encode()) if simple and mode == "symbols" else None
out = sys.stdout.buffer
for index, raw in enumerate(sys.stdin.buffer):
    path = os.fsdecode(raw.rstrip(b"\n"))
    try:
        with open(path, "rb") as source:
            for number, line in enumerate(source, 1):
                if line.isascii() and b"\0" not in line:
                    if symbols is not None and not symbols.search(line.lower()):
                        continue
                    if mode == "modules" and b"github.com/beamfall/" not in line:
                        continue
                out.write(b"%d:%d:" % (index, number) + line.rstrip(b"\n") + b"\n")
    except OSError as error:
        sys.exit(f"AGPL forbidden-symbol gate: cannot scan {path}: {error}")
' "$1" "$2"
}

scan_sources() {
  local mode="$1" pattern="$2" flags="$3" file state matches index line_no text
  local -a sources=()
  while IFS= read -r file; do
    [[ -n "$file" ]] || continue
    if [[ "$mode" == symbols ]]; then
      is_scanned_file "$file" || continue
    fi
    state=0; inspect "$file" || state=$?
    case "$state" in
      0) sources+=("$file") ;;
      2) cannot_scan "$file" ;;
    esac
  done
  [[ ${#sources[@]} -gt 0 ]] || return 0

  # Normalize grep's no-match only. pipefail must propagate a failed reader
  # or sed even if grep finds nothing. As in Bash command substitution, strip
  # NULs from the comment-free text before matching.
  matches="$(printf '%s\n' "${sources[@]}" | number_sources "$mode" "$pattern" | strip_line_comments |
    tr -d '\000' | { grep -a "$flags" -- "$pattern" || [[ $? == 1 ]]; })" || return 1
  while IFS=: read -r index line_no text; do
    [[ -n "$index" ]] || continue
    [[ "$index" =~ ^[0-9]+$ && "$line_no" =~ ^[0-9]+$ ]] || return 1
    file="${sources[$index]}"
    if [[ "$mode" == modules ]]; then
      emit_module "$file" "$line_no" "$text"
    elif ! allowed_match "$file" "$text"; then
      emit "$file" "$line_no" "$text"
    fi
  done <<<"$matches"
}

files="$(tracked_files)"
scan_sources symbols "$pattern" -iE <<<"$files"

# XCONTRACT-9 / ADR-0122 Amendment A §4: the AGPL<->proprietary firewall, machine
# enforced on the core side. The symbol scan above catches proprietary *concepts*
# written into this repo; it cannot catch the other direction — this repo taking a
# build-time dependency ON a proprietary sibling module. `github.com/beamfall/cloud`
# (beamfall-cloud) and `github.com/beamfall/relay` (beamfall-relay) are both
# all-rights-reserved modules. Core speaks the relay tunnel through its own
# re-implementation (internal/remoteaccess/relayproto.go) plus a copied golden-vector
# file precisely so that edge never exists; this pass keeps it that way.
#
# Scanned surfaces are the ones that can create the edge: the module manifests and
# every tracked Go source file. Comments are stripped first, so prose may name the
# repos (the ADRs do) while a live require/import may not.
proprietary_module_pattern='github\.com/beamfall/(cloud|relay)([/"[:space:]]|$)'

emit_module() {
  # emit_module <file> <line> <text>
  echo "AGPL proprietary module reference: $1:$2 - $3" >&2
  fail=1
}

go_files="$(tracked_files '*.go')"
scan_sources modules "$proprietary_module_pattern" -E <<<"go.mod
go.sum
$go_files"

if [[ "$fail" -ne 0 ]]; then
  echo "==> AGPL forbidden-symbol gate FAILED (ADR-0024 / invariant #7)" >&2
  exit 1
fi

echo "agpl-forbidden-symbols gate: clean"
