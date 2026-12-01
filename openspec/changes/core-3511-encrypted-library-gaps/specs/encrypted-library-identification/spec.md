## ADDED Requirements

### Requirement: File suppressions name their unmatched record

A file-scope suppression SHALL name the unmatched record it suppresses and SHALL be stored on that
record's plane. It SHALL hide only that file, not matching files in other Libraries or planes. A
suppression on a sealed plane SHALL be neither listed nor reset.

#### Scenario: Suppressing a file in an Encrypted Library

- **WHEN** a manager suppresses one unmatched file in an unsealed Encrypted Library
- **THEN** the suppression is stored on that Library's plane under that record
- **AND** an identical file in another Library stays listed

### Requirement: The provenance batch reads unsealed planes

`MediaMetadataProvenanceBatch` SHALL read provenance from the shared catalog and from every unsealed
Encrypted Library plane that owns the requested Media. It SHALL return nothing for Media on a sealed
plane.

#### Scenario: Provenance for encrypted Media

- **WHEN** provenance is requested for Media in an unsealed Encrypted Library
- **THEN** the provenance is read from that Library's plane

### Requirement: A failed artwork fetch is retried with capped backoff

A pending artwork action whose fetch fails SHALL be deferred, not dropped. The first retry SHALL be
due after one minute, and the delay SHALL double on each attempt, capped at six hours. After six
attempts the action SHALL be marked done. Replay SHALL pick only due actions and SHALL run
periodically while the server runs.

#### Scenario: A fetch fails and is retried

- **WHEN** an artwork fetch for a pending action fails
- **THEN** the action stays pending with one more attempt and a later due time
- **AND** it is not replayed before that due time

#### Scenario: The attempts run out

- **WHEN** the sixth attempt fails
- **THEN** the action is marked done and is not replayed again

### Requirement: Profile erasure clears identification actors

Erasing a profile SHALL clear `actor_profile_id` on identification revisions and suppressions in
the shared catalog and in every unsealed Encrypted Library plane. No other revision field SHALL
become mutable.

#### Scenario: A profile that fixed a match is erased

- **WHEN** a profile that recorded identification revisions is erased
- **THEN** those revisions keep their content and no longer name the profile
