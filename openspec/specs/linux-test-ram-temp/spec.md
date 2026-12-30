# linux-test-ram-temp Specification

## Purpose

Keep SQLite's flush on every commit from dominating Go test time on Linux, by running the tests'
temp files in a private RAM folder without changing the store or its durability setting.

## Requirements

### Requirement: Go tests on Linux use a private RAM temp folder

On Linux, `make test` and the full gate's App Store, coverage, Live TV Dev and `race-short` steps
SHALL run their Go commands with `TMPDIR` on a tmpfs that only that command and its children can
see, at a path outside `/dev` and `/mnt`. The command SHALL hold no capabilities, and Go's build
folder SHALL stay on disk. Other operating systems SHALL be unaffected.

#### Scenario: Step on a host that allows private mounts

- **WHEN** one of these steps starts on Linux
- **THEN** its tests' temp folder is a tmpfs, file permissions still apply to them, signals reach
  the command, and the temp files are gone when it ends

#### Scenario: Unchanged package runs again

- **WHEN** `go test` without `-count=1` runs twice in the RAM folder and a package has not changed
- **THEN** Go reuses that package's cached result, as it does on disk

### Requirement: Tests fall back to the disk

The command SHALL run with its temp folder unchanged, and a note on stderr SHALL give the reason,
when it runs as root, a mount tool is missing, the private mount is refused, or available memory is below the
minimum. Its exit status SHALL be the command's own.

#### Scenario: Low memory

- **WHEN** a command starts while available memory is below `RAM_TMP_MIN_FREE_MIB`
- **THEN** it runs on disk

#### Scenario: Root

- **WHEN** root starts the command
- **THEN** it runs on disk, because the namespace does not map the other users root's tests switch to

#### Scenario: Private mounts not allowed

- **WHEN** the host or container refuses a private user or mount namespace
- **THEN** it runs on disk

#### Scenario: Mount fails after the check

- **WHEN** the mount worked in the check and then fails for the command itself
- **THEN** the command runs on disk with no capabilities
