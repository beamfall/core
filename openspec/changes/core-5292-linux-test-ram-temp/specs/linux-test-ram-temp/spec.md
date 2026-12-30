## ADDED Requirements

### Requirement: Go tests on Linux use a private RAM temp folder

On Linux, the full gate's Go test steps and `make test` SHALL run each Go test binary with `TMPDIR`
and `GOTMPDIR` on a tmpfs that only that test binary and its children can see, at a path outside
`/dev` and `/mnt`. The test SHALL hold no capabilities. Other operating systems SHALL be unaffected.

#### Scenario: Test on a host that allows private mounts

- **WHEN** a Go test step starts a test binary on Linux
- **THEN** the test's temp folder is a tmpfs, file permissions still apply to the test, the test
  keeps the process id Go started, and its files are gone when it ends

#### Scenario: Program started by go run

- **WHEN** `go run` starts a program under the same `GOFLAGS`
- **THEN** the program runs with its temp folder unchanged

#### Scenario: Caller already uses -exec

- **WHEN** `GOFLAGS` already has an `-exec` when a Go test step starts
- **THEN** that `-exec` is kept

### Requirement: Tests fall back to the disk

A test binary SHALL run with its temp folder unchanged, and a note on stderr SHALL give the reason,
when a mount tool is missing, the private mount is refused, or available memory is below the
minimum.

#### Scenario: Low memory

- **WHEN** a test binary starts while available memory is below `RAM_TMP_MIN_FREE_MIB`
- **THEN** it runs on disk and its exit status is the test's own

#### Scenario: Private mounts not allowed

- **WHEN** the host or container refuses a private user or mount namespace
- **THEN** it runs on disk and its exit status is the test's own

#### Scenario: Mount fails for one test binary

- **WHEN** the mount worked in the check and then fails for the test itself
- **THEN** the test runs on disk with no capabilities, and its exit status is the test's own

### Requirement: Other gate steps keep their environment

The full gate SHALL restore `GOFLAGS` after its last Go test step, so a step it shares with a
preflight still reuses the preflight's pass.

#### Scenario: Selftest after the Go test steps

- **WHEN** the gate reaches a step after `race-short`
- **THEN** `GOFLAGS` has the value, or the absence, it had before the Go test steps
