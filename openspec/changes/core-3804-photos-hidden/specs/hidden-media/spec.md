## ADDED Requirements

### Requirement: A Profile can hide a photo from every other Profile

A Profile SHALL be able to mark a Media item Hidden from an unlocked (revealed) session, and
clear the mark from an unlocked session. Only the Profile that hid an item SHALL be able to
clear it. A locked session, another Profile, or a caller without a Profile SHALL get the same
answer an unknown Media id gets.

#### Scenario: Owner hides and unhides while unlocked

- **WHEN** a Profile's revealed session hides a visible photo and later unhides it
- **THEN** the photo is reported `hidden` to that session, then returns to every Profile

#### Scenario: Another Profile cannot change the mark

- **WHEN** another Profile, revealed or not, hides or unhides that photo
- **THEN** the request fails as unknown media and the mark is unchanged

### Requirement: Hidden Media never surfaces outside the owner's unlocked session

A Hidden Media item SHALL be excluded from every read path for every caller except the owner's
revealed session and server-internal full scans: Source lists, search, Library browse totals
and facets, entity Media counts, Collection members and covers, the media read, and the artwork
and byte routes.

#### Scenario: Other Profile reads every path

- **WHEN** another Profile, the ops token or a plugin grant reads any Media path
- **THEN** the Hidden photo is absent, and every by-id read answers as unknown

#### Scenario: Owner locked

- **WHEN** the owner's session is not revealed
- **THEN** the Hidden photo is absent from every path and the `hidden` Source is empty
