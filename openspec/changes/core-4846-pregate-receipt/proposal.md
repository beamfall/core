# Per-repo fast pre-gate before taking the gate slot

Ticket: CORE-4846 (queue:core:main).

## Why

On 2026-12-19, `android#97` lost two full machine gate slots to minute-long formatting and static
ceiling checks (`spotless`, `holderLineCeiling`). Requiring a fast per-repo `make pregate` (lint,
format, static ratchets/ceilings, no build-heavy steps) to pass and record a receipt for the exact
`HEAD` and working tree before `script/gate-slot.py` admits a caller to the gate queue keeps
cheap reds from occupying the single machine-wide gate slot.

## What Changes

- **Pregate receipts in `script/gate-slot.py`.**
  - `gate-slot.py pregate -- COMMAND [ARG ...]` runs `COMMAND` without taking the gate slot. When
    `COMMAND` exits 0, it records a passing pregate receipt for the repository root, full `HEAD`
    SHA and working-tree fingerprint under `<slot-dir>/pregate/`. When `COMMAND` fails, it revokes
    any existing receipt for that repository and exits with `COMMAND`'s status.
  - `gate-slot.py pregate --record` records a receipt directly for the current `HEAD` and working
    tree; `gate-slot.py pregate --check` verifies a matching receipt exists (exiting 0 or 65 with
    `PREGATE_REQUIRED`).
- **Enqueue enforcement.**
  - `gate-slot.py enqueue` (and the legacy `gate-slot.py -- COMMAND` form, plus `gate_latest.py`'s
    `Slot.join()`) checks for a passing pregate receipt for the caller's repository, `HEAD` and
    working tree before joining the queue whenever `--require-pregate` or
    `BEAMFALL_GATE_SLOT_REQUIRE_PREGATE=1` is set, or automatically when the caller's repository
    `Makefile` defines a `pregate:` target (unless `--no-require-pregate` or
    `BEAMFALL_GATE_SLOT_REQUIRE_PREGATE=0` is set).
  - Without a matching receipt, enqueue is refused before creating a queue entry with exit 65 and
    `PREGATE_REQUIRED`. Re-entrant callers already running under a held slot are not blocked.
- **Core `make pregate`.**
  - `Makefile` exposes `pregate`, running Core's fast format, lint and static ratchet/policy
    checks (no Go test, race, coverage, image-build or web-build lanes) under
    `python3 script/gate-slot.py pregate -- ...`, finishing in under ~3 minutes.

## Non-goals

- Adding `make pregate` targets in sibling product repositories (`beamfall-android`,
  `beamfall-apple`, `beamfall-web`, `oscillux`, etc.): each independent repository adds its own
  `pregate:` target on its own branch, at which point `script/gate-slot.py` automatically
  enforces pregate receipts for that repository without breaking unmigrated repositories.
