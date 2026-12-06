## ADDED Requirements

### Requirement: Access-scoped Live Source pages

Core SHALL expose provider-neutral keyset pages for a live Library's lineup. A page SHALL use the
stable order `(position, Media id)`, enforce a conservative item and byte maximum, return an
explicit `truncated` flag and opaque continuation cursor, and SHALL NOT require the full lineup to
be materialized before returning the first page.

#### Scenario: First page of a large lineup

- **WHEN** an authorized client reads the first page of a 5,000-source lineup with a small limit
- **THEN** Core returns at most that limit, reports truncation, and supplies a cursor for the next
  row without scanning or serializing the remaining sources into the response

#### Scenario: Scope cannot widen

- **WHEN** a cursor is replayed under a different Profile, Library visibility or certification
  scope
- **THEN** Core refuses it with the same restart-safe cursor error used for an invalid token and
  returns no lineup data

#### Scenario: Lineup changes between pages

- **WHEN** a provider refresh changes the lineup generation after a page was read
- **THEN** Core refuses the prior cursor and tells the client to restart from the first page

### Requirement: Live Source continuation safety

A Live Source cursor SHALL be authenticated, bounded, expiring and bound to the Library, Profile
authorization scope, query, sort and lineup generation. It SHALL contain no provider key, locator,
endpoint, credential, header or hidden-Library count.

#### Scenario: Cursor content is provider neutral

- **WHEN** Core returns a continuation for a provider-backed lineup
- **THEN** the opaque token exposes neither provider configuration nor hidden-Library cardinality

### Requirement: Visible-window guide pages

Core SHALL expose guide pages for a bounded half-open time window and an optional bounded set of
visible Live Source Media ids. It SHALL execute one bounded read, not one provider or database
read per source, use stable `(start, Live Source Media id)` keyset ordering, and return honest
truncation and continuation. The existing Library, Profile, source-lock and slot-withholding policy
SHALL be evaluated on every page.

#### Scenario: Virtualized visible window

- **WHEN** a guide supplies the ids of the rows currently visible on screen
- **THEN** Core returns only overlapping slots for those visible sources in one bounded read

#### Scenario: Hidden source id

- **WHEN** the supplied id names a source hidden by the current Profile policy
- **THEN** no slot or existence signal for that source is returned

### Requirement: Live page freshness validators

Each Live Source and guide page SHALL return an opaque version bound to its representation,
lineup generation and current authorization scope. A version minted for another Profile, Library,
query or policy SHALL not suppress a response.

#### Scenario: Unchanged page

- **WHEN** a client repeats the same authorized page request with its current version
- **THEN** Core returns `notModified: true` without returning the page items

#### Scenario: Authorization changes

- **WHEN** the Profile's Reveal, Library or certification scope changes after a version was minted
- **THEN** the old version does not match and Core evaluates and returns the newly authorized page

### Requirement: Conditional Live page response

When the client supplies `ifVersion` and the authorized representation is unchanged, Core SHALL
return `notModified`, no items, and no continuation. A lineup page SHALL echo the exact now/next
instant used so a client can repeat the identical conditional request.

#### Scenario: Reuse the evaluated instant

- **WHEN** a client repeats a lineup request using the returned `at` and version
- **THEN** Core evaluates the identical now/next representation for conditional reuse

### Requirement: Live page resource limits and cancellation

Core SHALL bound cursor and validator length, requested Live Source ids, id length, page items,
estimated encoded page bytes, accumulated items across a cursor chain and cursor lifetime. It
SHALL check cancellation during database work and response mapping. A limit breach SHALL fail
closed or stop at the last complete item with an honest continuation as appropriate.

#### Scenario: Oversized request

- **WHEN** a client supplies too many source ids or an oversized cursor or validator
- **THEN** Core refuses the request before guide rows are read

#### Scenario: Cancelled page

- **WHEN** the request context is cancelled during a page read or mapping
- **THEN** Core stops work and returns the cancellation without continuing in the background

### Requirement: Legacy Live Source read compatibility window

Core SHALL retain the existing `liveSources` and `liveSchedule` fields for a documented migration
window. They SHALL remain bounded and preserve their existing authorization semantics, while the
page fields are the required contract for new clients and for large lineups.

#### Scenario: Existing client during migration

- **WHEN** an existing client uses a legacy live read within its published bounds
- **THEN** Core serves it without changing the legacy response shape
