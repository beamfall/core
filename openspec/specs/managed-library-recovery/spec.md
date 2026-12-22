# managed-library-recovery Specification

## Purpose

Keep encrypted Libraries recoverable after shutdown, backup and restore. Recover a quarantined catalog into
a separate copy without changing the original. Never carry temporary access into a restored or recovered copy.

## Requirements

### Requirement: Hybrid recipients for encrypted library sets

The production directory sealer SHALL require the hybrid ML-KEM-768 and X25519
recipient for new Backup Sets containing encrypted Library catalogs. Historical
envelopes SHALL remain readable with the correct Backup Key.

#### Scenario: An installation retains only its legacy public recipient
- **WHEN** the server attempts a new Backup Set containing an encrypted Library
- **THEN** it requests a recipient upgrade without publishing a classical-only set
- **AND** the owner can still restore historical sets and upgrade the recipient

### Requirement: Clean shutdown preserves open encrypted catalogs

The server SHALL prevent new catalog unlocks during final checkpoint and
seal each registered encrypted library before store close. The service and
in-process Close SHALL share the operation. Failure SHALL be reported
without key material and SHALL NOT discard recoverable working state.

#### Scenario: Shutdown while unlocked
- **WHEN** the server stops with committed changes in passphrase or automatic libraries
- **THEN** each successful checkpoint removes its working copy
- **AND** restart respects the previous unlock policy and recovers the latest committed changes

#### Scenario: Checkpoint failure
- **WHEN** a library cannot be sealed
- **THEN** the server reports shutdown failure and preserves recovery state
- **AND** unrelated libraries still get a checkpoint attempt
- **AND** leftover plaintext remains quarantined at startup

#### Scenario: Interrupted plaintext removal
- **WHEN** the process dies after the new seal is durable and the working copy is renamed for removal
- **THEN** startup finishes the removal and the library unlocks from the new seal
- **AND** a working copy that still has its original name remains quarantined

### Requirement: Restored sessions lose temporary authority

Restore and rollback SHALL clear session elevation and Reveal and invalidate
existing Reveal generations before publishing the staged catalog, retaining
durable permissions and supporting snapshots predating those columns.

#### Scenario: An elevated session was captured
- **WHEN** the operator restores a verified snapshot with an elevated revealed session
- **THEN** the session has neither temporary privilege on first start or restart

### Requirement: Restored managed media uses the receiving data root

On unseal the Store SHALL resolve managed ingest references against the receiving
data root before registration, validating the library, shard and digest. It SHALL
keep external references separate and SHALL NOT fall back to old managed paths.
A database restore alone SHALL NOT establish media completeness.

#### Scenario: A different root receives the backup and the original objects
- **WHEN** an operator unlocks a restored encrypted library on a fresh installation
- **THEN** managed originals are resolved under the receiving root and verified separately
- **AND** missing or damaged media cannot be reported as a verified library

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
