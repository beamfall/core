#!/usr/bin/env bash
# check-pins.sh — fail when pins.env drifts from the versions core itself declares (CORE-4852):
# Go from go.mod, golangci-lint and govulncheck from .github/workflows/gate.yml, and Node from
# beamfall-web's engines when that sibling checkout is present.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
core=$(cd "$here/../../.." && pwd)
# pins.env is KEY=VALUE lines read as docker build arguments, not shell: read it as data.
pin() { sed -n "s/^$1=//p" "$here/pins.env"; }
GO_VERSION=$(pin GO_VERSION) NODE_VERSION=$(pin NODE_VERSION)
GOLANGCI_LINT_VERSION=$(pin GOLANGCI_LINT_VERSION) GOVULNCHECK_VERSION=$(pin GOVULNCHECK_VERSION)
bad=0
check() { # check NAME PINNED DECLARED WHERE
  if [ "$2" != "$3" ]; then
    echo "check-pins: $1 is $2 in pins.env but $3 in $4" >&2; bad=1
  fi
}
check Go "$GO_VERSION" "$(awk '$1 == "go" { print $2; exit }' "$core/go.mod")" go.mod
workflow=$core/.github/workflows/gate.yml
check golangci-lint "$GOLANGCI_LINT_VERSION" \
  "$(sed -n 's/^ *GOLANGCI_LINT_VERSION: *//p' "$workflow")" "$workflow"
check govulncheck "$GOVULNCHECK_VERSION" \
  "$(sed -n 's/^ *GOVULNCHECK_VERSION: *//p' "$workflow")" "$workflow"
# The workspace is two levels above core's shared git directory, worktrees included.
web=$(dirname "$(dirname "$(cd "$core" && cd "$(git rev-parse --git-common-dir)" && pwd)")")/beamfall-web/package.json
checked="go.mod and gate.yml"
if [ -f "$web" ]; then
  checked="go.mod, gate.yml and beamfall-web"
  check Node "$NODE_VERSION" "$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["engines"]["node"].lstrip("=v^~ "))' "$web")" "$web"
fi
[ "$bad" -eq 0 ] && echo "check-pins: pins.env matches $checked"
exit "$bad"
