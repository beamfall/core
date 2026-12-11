## ADDED Requirements

### Requirement: Profiles keep private bookmarks on Media

Core SHALL store bookmarks per Profile: a Media, a position in seconds and an optional note of at
most 1 KiB. A Profile SHALL hold at most 2000 bookmarks. Every bookmark read and write SHALL be
scoped to the session Profile, and an unknown bookmark id and another Profile's bookmark id SHALL
give the same not-found error.

#### Scenario: Another Profile's bookmark

- **WHEN** a Profile reads, updates or deletes a bookmark another Profile created
- **THEN** the bookmark is not listed and the write fails as not found
- **AND** the other Profile's bookmark is unchanged

#### Scenario: Caps

- **WHEN** a note is longer than 1 KiB or the Profile already holds 2000 bookmarks
- **THEN** the write is refused with a client error and nothing is stored

### Requirement: Bookmarks respect the parental ceiling

Core SHALL refuse to create or update a bookmark on Media outside the Profile's ceiling and SHALL
omit such bookmarks from listings.

#### Scenario: Media above the ceiling

- **WHEN** a restricted Profile bookmarks Media its ceiling hides
- **THEN** the write fails as an unknown item

### Requirement: Bookmarks follow the Profile's data lifecycle

Bookmark deletes SHALL be audited. Bookmarks SHALL be included in the Profile's My Data export and
SHALL be removed with the Profile, with the Media's history for that Profile and with orphaned Media.

#### Scenario: Profile deletion

- **WHEN** a Profile is deleted
- **THEN** its bookmarks are deleted
