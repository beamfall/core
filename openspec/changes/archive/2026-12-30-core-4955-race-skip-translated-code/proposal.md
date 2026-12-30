# Stop race-checking translated SQLite and WebAssembly compiler code

Ticket: CORE-4955 (`queue:core:main`).

## Why

`race-short` is the longest gate step (25 to 30 minutes on the Mac) and has hit its 1800-second
package limit in `cmd/beamfall`. Go's `-race` flag instruments every dependency, including
`modernc.org/sqlite/lib`, which is SQLite translated from C. Opening and migrating a fresh test
database then takes over ten seconds instead of a fraction of one, in every test that needs one.

## What Changes

- Every `go test -race` command in `script/race-test.sh` builds these packages without race
  instrumentation: `modernc.org/sqlite/lib` and wazero's `wazevo/backend` and `wazevo/ssa` compiler
  packages. They and `modernc.org/libc` are also built without unsafe-pointer checks.
- Core, the Go SQLite driver, `modernc.org/libc`, the wazero runtime and all other packages stay
  instrumented.
- `make race-prove` builds with the same settings and must also catch a deliberate race on a buffer
  passed to the database driver.

## Trade-off

A data race confined to the excluded packages is no longer reported. SQLite keeps its state in
memory outside the Go heap, which the detector does not track, so little was checked there.

The linker keeps one copy of a generic function that several packages share. If it keeps one compiled
in an excluded package, races inside that function are missed too.

## Non-goals

- Changing which packages or tests the race tiers run, or their time limits.
