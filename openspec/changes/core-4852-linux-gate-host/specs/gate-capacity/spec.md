## ADDED Requirements

### Requirement: Each gate host has its own slot

`script/gate-slot.py --host HOST` SHALL queue callers for HOST separately from the local slot and
from every other host, and `status --host HOST` SHALL list only HOST's holder and waiters. A
malformed host name SHALL be a usage error.

#### Scenario: Gates on two hosts run together

- **WHEN** one caller holds the local slot and another enqueues with `--host tower`
- **THEN** the second runs at once, and a third caller with `--host tower` waits for it

### Requirement: A remote gate binds the tree it was given

`script/gate-host.sh run` and a routed `make gate` SHALL refuse a checkout with uncommitted or
untracked changes, SHALL check out HEAD's tree on the host, and SHALL report success only when the
host prints a verdict line with `rc=0` and reports gating HEAD's tree. A missing verdict line SHALL
be a failure.

#### Scenario: Dirty checkout

- **WHEN** `make gate` is routed to a host and the worktree has an untracked file
- **THEN** it exits 2 naming the change and nothing is sent to the host

#### Scenario: Lost connection

- **WHEN** the ssh connection drops before the host prints its verdict
- **THEN** the gate fails and the host removes the run's container

### Requirement: A routed gate still runs the macOS-only steps on the Mac

A `make gate` routed to a Linux host SHALL run `make gate-linux` there and then the steps that
`gate.sh` skips off macOS on this machine under its local slot, and SHALL pass only if both pass
and HEAD's tree is unchanged at the end. An unrouted `make gate` SHALL run as before.

#### Scenario: Routed core gate

- **WHEN** a core worktree routed to `tower` runs `corvint-tasks gate run --gate gate`
- **THEN** the Linux steps run on tower, the web UI E2E smoke runs on the Mac, and the receipt
  records the combined status for HEAD's tree
