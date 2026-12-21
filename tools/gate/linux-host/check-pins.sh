#!/usr/bin/env bash
# check-pins.sh — fail when pins.env drifts from the versions core itself declares (CORE-4852):
# Go from go.mod, and golangci-lint, govulncheck and the Node major from .github/workflows/gate.yml;
# and when the Debian base is named by a tag rather than a digest.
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
# Core does not pin a Node release; its gate workflow names the major version.
check "Node major" "${NODE_VERSION%%.*}" \
  "$(sed -n 's/^ *node-version: *//p' "$workflow" | head -n 1)" "$workflow"
# The image name is a hash of pins.env and the Dockerfile: a base named by tag could change under it.
# The Dockerfile's default must be the same pin, so a build without provision.sh gets it too.
debian_image=$(pin DEBIAN_IMAGE)
case $debian_image in
  *@sha256:????????????????????????????????????????????????????????????????) ;;
  *) echo "check-pins: DEBIAN_IMAGE must name the base image by digest (NAME@sha256:...)" >&2; bad=1 ;;
esac
check "DEBIAN_IMAGE" "$debian_image" "$(sed -n 's/^ARG DEBIAN_IMAGE=//p' "$here/Dockerfile")" \
  "$here/Dockerfile's ARG default"
[ "$bad" -eq 0 ] && echo "check-pins: pins.env matches go.mod, $workflow and the Dockerfile default"
exit "$bad"
