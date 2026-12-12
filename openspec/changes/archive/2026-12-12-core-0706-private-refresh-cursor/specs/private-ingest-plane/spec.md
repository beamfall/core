## ADDED Requirements

### Requirement: Library-wide refresh cursors for Encrypted Libraries stay on the plane

The `library-metadata-refresh` job SHALL keep its Media-ID cursor for an Encrypted Library on that
Library's own plane and SHALL write only counts to the shared job checkpoint. The plane cursor
SHALL move only after the checkpoint is written, and SHALL be cleared when the walk finishes. A
plaintext Library SHALL keep its cursor in the checkpoint, and a sealed plane SHALL refuse cursor
reads and writes.

#### Scenario: Encrypted refresh checkpoints name no Media

- **WHEN** the refresh job walks an unsealed Encrypted Library across several claims
- **THEN** no checkpoint written to the shared jobs table contains a Media ID of that Library,
  every Media is visited, and the plane cursor is cleared after the final claim

#### Scenario: Plane cursor failure replays instead of skipping

- **WHEN** the checkpoint lands but the plane cursor write fails
- **THEN** the claim fails and the next claim resumes from the previous plane cursor, revisiting
  that batch rather than skipping it

#### Scenario: Sealed plane refuses the cursor

- **WHEN** the Encrypted Library is sealed
- **THEN** reading or writing its job cursor returns `ErrEncryptedLibraryDBDisabled` and nothing
  is written to `catalog.db` or `events.db`
