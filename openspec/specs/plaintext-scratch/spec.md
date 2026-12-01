# plaintext-scratch Specification

## Purpose

Defines where Beamfall may hold plaintext copies of backups and uploads while it works on them: backup staging stays under the data directory, never on the backup destination, and startup refuses to serve while plaintext scratch it cannot erase remains.

## Requirements

### Requirement: Backups stage plaintext only under the data directory

A backup SHALL stage its plaintext snapshot only under the server's data directory, in a 0700
staging root, and SHALL write only the sealed envelope and its receipt to the backup destination.
Every backup and every prune SHALL remove leftover staging from the data-dir staging root and legacy
`.beamfall-backup-staging-*` directories from the destination, without following symlinks out of
either root and without removing a running backup's staging.

#### Scenario: Crash while sealing

- **WHEN** the server stops while a backup is sealing its snapshot
- **THEN** the destination holds no plaintext file from that backup

#### Scenario: Legacy staging on the destination

- **WHEN** a destination holds a `.beamfall-backup-staging-*` directory from an older release
- **THEN** the next backup or prune to that destination removes it

#### Scenario: Planted symlink

- **WHEN** a staging entry is a symlink to a directory outside its root
- **THEN** the sweep removes the link and leaves the target untouched

### Requirement: Startup refuses undeletable plaintext scratch

Startup SHALL erase artwork import scratch and backup staging before serving. When either cannot be
erased, startup SHALL fail with an error that names the scratch, says it may hold plaintext, and
tells the operator to fix its permissions or remove it and restart.

#### Scenario: Undeletable import scratch

- **WHEN** artwork import scratch holds a file startup cannot remove
- **THEN** startup fails with the refusal error and serves nothing

#### Scenario: Operator repairs the scratch

- **WHEN** the operator fixes the scratch permissions and restarts
- **THEN** startup erases the scratch and serves
