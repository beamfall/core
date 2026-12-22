## ADDED Requirements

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
