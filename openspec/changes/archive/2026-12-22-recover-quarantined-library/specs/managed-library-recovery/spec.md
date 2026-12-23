## ADDED Requirements

### Requirement: Operator recovery of a quarantined catalog

An offline operator SHALL supply the local administrator password and library
recovery key to recover one quarantined catalog into a new private copy. The
server SHALL leave the original intact and never repair on ordinary unlock.

#### Scenario: Recover committed metadata
- **WHEN** the stopped server has one unambiguous working catalog and valid credentials
- **THEN** checkpoint committed WAL data, authenticate the resealed result and publish a separate copy with temporary privileges expired

#### Scenario: Reused write-ahead log
- **WHEN** the log holds committed data followed by frames from an earlier log generation
- **THEN** recover the committed data
- **AND** refuse a log whose tail is damaged, zeroed or uncommitted

#### Scenario: Refusal or interrupted recovery
- **WHEN** a lock, credential, identity, integrity, staging or path check fails
- **THEN** preserve the original, do not publish a result and report a redacted outcome
