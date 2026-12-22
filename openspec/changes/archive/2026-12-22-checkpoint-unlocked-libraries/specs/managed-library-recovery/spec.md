## ADDED Requirements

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
