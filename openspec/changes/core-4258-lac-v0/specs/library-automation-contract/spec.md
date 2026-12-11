## ADDED Requirements

### Requirement: Media lookup by file path

`GET /v1/lookup/path` with the query parameter `path` SHALL return, under the `read-catalog`
scope, the Media visible to the caller that own a file stored at that absolute server path and
not marked missing, in a `media` array of at most 20 items with the fields of
`GET /v1/media/{mediaID}`. Media the caller cannot see SHALL be omitted exactly as Media that do
not exist.

#### Scenario: Visible file

- **WHEN** a key with `read-catalog` looks up the path of a file of a visible Media
- **THEN** the response lists that Media

#### Scenario: Hidden or unknown file

- **WHEN** the path belongs to no Media, or only to Media outside the key's Library or Reveal scope
- **THEN** the response is `{"media":[]}` with status 200

#### Scenario: Relative or missing path

- **WHEN** a client omits `path` or sends a path that is not absolute
- **THEN** the response is 400

### Requirement: Availability query

`GET /v1/availability` SHALL take, under the `read-catalog` scope, exactly one of an external
identifier (`scheme` and `value`) or a `mediaID`. An identifier SHALL match the Media carrying it
as an external identifier and the Media whose stored metadata match came from a plugin scraper
whose by-ID lookup scheme is that scheme.

#### Scenario: Container identifier

- **WHEN** a key looks up an identifier that a scraper matched for several member Media
- **THEN** every visible member counts toward the answer

#### Scenario: Ambiguous query

- **WHEN** a client sends neither form, both forms, or only one of `scheme` and `value`
- **THEN** the response is 400

### Requirement: Availability status and counts

The availability answer SHALL carry a `status` of `available`, `partial` or `unavailable`, a
`known` count, a `present` count and a `media` array of at most 50 present Media. `known` SHALL
count matched Media in Libraries the caller can see, trashed Media included; `present` SHALL count
the untrashed ones. The status SHALL be `unavailable` when `present` is 0, `available` when
`present` equals `known`, and `partial` otherwise.

#### Scenario: Whole container present

- **WHEN** every visible Media matched by a container identifier is untrashed
- **THEN** the status is `available` and `present` equals `known`

#### Scenario: Trashed member

- **WHEN** one of several matched Media is in the trash
- **THEN** the status is `partial` and `known` exceeds `present` by one

#### Scenario: Trashed item

- **WHEN** the only matched Media is in the trash
- **THEN** the status is `unavailable` with `known` 1 and `present` 0

#### Scenario: Purged or hidden item

- **WHEN** the matched Media was purged from the trash, or is outside the key's Library or Reveal scope
- **THEN** the status is `unavailable` with both counts 0

### Requirement: Library Automation Contract corpus

Core SHALL keep a golden request/response corpus for the Library Automation Contract routes,
compared in tests and regenerated only with `BEAMFALL_UPDATE_GOLDEN=1`.

#### Scenario: Response drift

- **WHEN** a change alters a Library Automation Contract response for the corpus fixture
- **THEN** the conformance test fails until the corpus is regenerated and reviewed
