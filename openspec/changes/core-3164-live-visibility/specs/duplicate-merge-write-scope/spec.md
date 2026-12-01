## ADDED Requirements

### Requirement: Duplicate merges check live Library visibility inside the write

A duplicate merge SHALL resolve the caller's live session, Profile, Library grants, certification
ceilings, device role and Reveal state inside the catalog write transaction, and SHALL trash a
cluster member only when it is visible to both the request-time filter and that live policy.

#### Scenario: Reveal exited before the write

- **WHEN** a session exits Reveal after the merge request authenticated and before its write
  transaction runs, and the Library is restricted
- **THEN** the merge is refused as an unknown Library and no Media is trashed

#### Scenario: Library grant revoked before the write

- **WHEN** the caller's Profile loses the Library grant after authentication
- **THEN** the merge is refused and no Media is trashed

#### Scenario: Credential no longer valid

- **WHEN** the device is revoked, the session expires, the Profile is disabled or the device loses
  the Manager role before the write
- **THEN** the merge is refused with the live-scope error and nothing is committed

#### Scenario: Member hidden by a live ceiling

- **WHEN** a scoped caller merges a cluster in which one member is above its certification ceiling
- **THEN** only the visible members are trashed and the hidden member stays live

### Requirement: Trash restore checks live Library visibility inside the write

Restoring a trashed Media SHALL check, inside the catalog write transaction, that its Library is
visible to both the request-time filter and the caller's live policy, and SHALL commit only while
the session is still valid.

#### Scenario: Reveal exited before the restore

- **WHEN** a session exits Reveal after the restore request authenticated, and the Library is
  restricted
- **THEN** the restore is refused as not found and the Media stays in Trash

#### Scenario: Credential no longer valid

- **WHEN** the device is revoked, the session expires, the Profile is disabled or the device loses
  the Manager role before the restore
- **THEN** the restore is refused with the live-scope error and nothing is committed
