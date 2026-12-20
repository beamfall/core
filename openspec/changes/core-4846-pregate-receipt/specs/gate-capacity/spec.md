## ADDED Requirements

### Requirement: Pregate records a head-bound receipt without taking the gate slot

`script/gate-slot.py pregate -- COMMAND [ARG ...]` SHALL run `COMMAND` without queueing for the
machine gate slot. When `COMMAND` exits 0, it SHALL record a passing pregate receipt keyed to the
caller's repository root, full `HEAD` SHA and working-tree fingerprint under the slot store's
`pregate/` directory. When `COMMAND` exits non-zero, it SHALL NOT record a passing receipt, SHALL
revoke any existing receipt for that repository, and SHALL return `COMMAND`'s exit status.

#### Scenario: Passing pregate records a receipt without waiting on the slot

- **WHEN** another process holds the machine gate slot and a caller runs
  `script/gate-slot.py pregate -- COMMAND` where `COMMAND` exits 0
- **THEN** `COMMAND` runs immediately without waiting for the slot and a passing receipt is stored
  for the repository's current `HEAD` and working tree

#### Scenario: Failing pregate revokes any existing receipt

- **WHEN** a repository has a passing pregate receipt for `HEAD` and `script/gate-slot.py pregate -- COMMAND` exits non-zero
- **THEN** the existing receipt is removed and `script/gate-slot.py pregate --check` exits 65 with `PREGATE_REQUIRED`

### Requirement: Gate enqueue refuses a head without a passing pregate receipt

When pregate enforcement is active (`--require-pregate`, `BEAMFALL_GATE_SLOT_REQUIRE_PREGATE=1`,
or a `Makefile` defining `pregate:` unless disabled via `--no-require-pregate` or
`BEAMFALL_GATE_SLOT_REQUIRE_PREGATE=0`), `script/gate-slot.py` and `gate_latest.py` SHALL refuse
enqueue without a matching passing pregate receipt for `HEAD` and the working tree, before
creating a queue entry, exiting 65 with `PREGATE_REQUIRED`. Re-entrant callers SHALL NOT be
refused.

#### Scenario: Missing receipt refuses enqueue without queueing

- **WHEN** a repository with a `pregate:` target in its `Makefile` runs `script/gate-slot.py enqueue -- COMMAND` without a passing pregate receipt
- **THEN** `COMMAND` does not start, no queue entry is created, stderr contains `PREGATE_REQUIRED`, and the exit status is 65

#### Scenario: Stale receipt after a new commit or working-tree edit is refused

- **WHEN** a passing pregate receipt was recorded at commit A, and either a new commit B is made or
  a tracked file is modified
- **THEN** `script/gate-slot.py enqueue -- COMMAND` refuses with exit 65 and `PREGATE_REQUIRED`

#### Scenario: Matching receipt allows enqueue

- **WHEN** a passing pregate receipt exists for the repository's current `HEAD` and working tree
- **THEN** `script/gate-slot.py enqueue -- COMMAND` joins the queue and runs `COMMAND`

### Requirement: Core exposes a fast make pregate target

Core's `Makefile` SHALL expose a `pregate` target that runs Core's fast format, lint and static
ratchet/policy checks (excluding Go test, race, coverage, image-build and web-build lanes) through
`script/gate-slot.py pregate -- ...`, recording a passing receipt on exit 0.

#### Scenario: Running make pregate records a receipt for Core

- **WHEN** `make pregate` succeeds in Core
- **THEN** `python3 script/gate-slot.py pregate --check` exits 0 for that checkout's `HEAD`
