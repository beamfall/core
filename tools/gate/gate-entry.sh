#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

# The executable lines below are an exact list: tools/gate/secret-scan_test.sh rejects any
# added, removed or reordered command. Change the list and that test together.

if [ "${BEAMFALL_GATE_FIXTURE_GUARDED:-0}" != 1 ]; then
  exec python3 script/gate-fixture-guard.py -- "$0" "$@"
fi

# CORE-4852: only `make gate` sets GATE_HOST_ROUTE. A worktree routed to a Linux gate host gates
# there and runs only the macOS-only steps here; its status is this gate's status for its tree.
# The coordinator keeps latest-wins for the worktree without holding the Mac's slot or capacity.
if [ "${GATE_HOST_ROUTE:-0}" = 1 ]; then
  host="$(script/gate-host.sh route --resolve)"
  if [ "$host" != local ]; then
    exec env GATE_LATEST_ROUTED=1 python3 tools/gate/gate_latest.py -- script/gate-host.sh gate "$host"
  fi
  # CORE-5222: selection is complete. Local steps must see the same
  # environment as preflight, which never requests host selection.
  unset GATE_HOST_ROUTE
fi

if [ "${GATE_PREFLIGHT:-0}" != 1 ]; then
  make seeded-red-canary-controls
  make relay-vector-freshness-prove relay-vector-freshness
  python3 script/consumer_pin_freshness_test.py
fi
# CORE-1318: cheap, so preflight runs it too instead of finding a stale pin only
# after a full gate.
python3 script/consumer-pin-freshness.py
# CORE-4842: stale sibling checkouts credit feature cells GitHub main does not,
# so refuse them before taking the slot, in preflight as well. The name=sha
# lines it prints let the ratchet refuse a sibling that moves while the gate
# waits for the slot.
BEAMFALL_SIBLINGS_VERIFIED="$(make -s --no-print-directory sibling-freshness)"
export BEAMFALL_SIBLINGS_VERIFIED
exec python3 tools/gate/gate_latest.py -- tools/gate/gate.sh "$@"
