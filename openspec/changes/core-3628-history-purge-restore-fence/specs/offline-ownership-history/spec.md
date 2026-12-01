## ADDED Requirements

### Requirement: A Media purge fences earlier reports

Core SHALL refuse, as a history mismatch, a guarded report for a Media ID that was purged while
the owner's history token is no newer than that purge, and SHALL replace that owner's token when
it refuses. Reports for other Media and reports under a token issued after the purge SHALL be
unaffected. The purge records SHALL stay bounded.

#### Scenario: A report observed before the purge is refused after a re-import

- **WHEN** a Media is purged, the same content is imported again, and a report for it names the
  token the owner held before the purge
- **THEN** the report is refused as a history mismatch, writes no history, and the owner's token
  is replaced

#### Scenario: A token issued after the purge is admitted

- **WHEN** an owner's token is issued or replaced after the purge and a report for the re-imported
  Media names it
- **THEN** the report is applied

#### Scenario: The server clock steps back

- **WHEN** the server clock is earlier at the purge than when the owner's token was issued
- **THEN** a report naming that token for the purged Media is still refused

#### Scenario: A token is issued while the clock is behind the fence

- **WHEN** the server clock is earlier than a purge fence and an owner's token is issued or
  replaced
- **THEN** the token is stamped after the fence and a report naming it for the re-imported Media
  is applied

### Requirement: A restored database serves fresh history tokens

A backup restore or rollback SHALL replace every live history token before the restored database
is served, and SHALL keep tombstones.

#### Scenario: A report naming the backup's token is refused

- **WHEN** a backup is restored and a report names the token recorded in that backup
- **THEN** the report is refused as a history mismatch and the restored position is unchanged

#### Scenario: A deleted Profile stays deleted

- **WHEN** a backup holding a tombstoned owner is restored
- **THEN** that owner's token is still tombstoned
