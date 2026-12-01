## MODIFIED Requirements

### Requirement: Fix Match reads are available for visible Media

Managers SHALL be able to read the current match, the searchable scrapers and the locked field
values for visible Media, including Media in an unsealed Encrypted Library. A recorded searchable
scraper from the owning plugin SHALL come first, then the rest in declaration order. Encrypted
Library Media SHALL be served from its own plane, and Media on a sealed plane SHALL be refused.

#### Scenario: A manager opens Fix Match for an identified item

- **WHEN** a manager opens Fix Match for visible Media with a recorded match
- **THEN** the current match includes its recorded source and candidate, and the stored title and year
- **AND** the first searchable scraper is the sole default when at least one exists
- **AND** the manager can read the item's manually locked values

#### Scenario: A manager opens Fix Match in an Encrypted Library

- **WHEN** a manager opens Fix Match for visible Media in an unsealed Encrypted Library
- **THEN** the current match, the scrapers and the locked values are read from that Library's plane
- **AND** none of them are written to the shared catalog

#### Scenario: The Encrypted Library is sealed

- **WHEN** Fix Match is requested for Media whose Encrypted Library plane is sealed
- **THEN** the request is refused as unknown Media and returns no data

## ADDED Requirements

### Requirement: A Fix Match retry with a client request ID applies once

The `fixMatch` mutation SHALL accept an optional client `requestID` of 8 to 128 letters, digits,
`-` or `_`. A repeat of the same intent with the same `requestID` SHALL replay the committed
revision, not apply a second one. Reusing the `requestID` for a different intent SHALL be refused
with `CONFLICT`. A malformed `requestID` SHALL be refused with `INVALID`. The web client SHALL reuse
one request ID per intent until that intent is confirmed.

#### Scenario: A retried apply is replayed

- **WHEN** a manager's `fixMatch` call is retried with the same `requestID` and the same intent
- **THEN** exactly one fix-match revision is recorded

#### Scenario: A request ID is reused for another intent

- **WHEN** a `fixMatch` call reuses a committed `requestID` with a different intent
- **THEN** the call is refused with `CONFLICT` and nothing is applied
