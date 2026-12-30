# gate-race-instrumentation Specification

## Purpose

Keep translated SQLite code from dominating the race tiers' run time, while Beamfall code and the
database driver stay checked and every gate proves that the detector works.

## Requirements

### Requirement: Race tiers exclude only named third-party code from instrumentation

Every race tier SHALL run `go test -race` with one shared set of build flags that turns race
instrumentation off only for `modernc.org/sqlite/lib` and wazero's `wazevo/backend` and
`wazevo/ssa` packages. Beamfall packages, the Go SQLite driver and every other dependency SHALL stay
instrumented.

#### Scenario: Any race command

- **WHEN** a short, sharded, full or full-lane race run builds or lists tests
- **THEN** its `go test -race` command carries the shared build flags

### Requirement: The detector is proven live through the database driver

`make race-prove` SHALL use the shared build flags and SHALL fail unless the detector reports both
the deliberate in-memory race and a deliberate race on a buffer passed to the database driver.

#### Scenario: A database race goes unreported

- **WHEN** the in-memory race is reported and the database race is not
- **THEN** `make race-prove` fails and names the missing test
