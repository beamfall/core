## ADDED Requirements

### Requirement: Generic date-histogram Source vocabulary

Core SHALL support a `"date-histogram"` Source kind with required `dateField` (a declared
`Type: "date"` Media field), optional `granularity` (`"year" | "month" | "day"`, default
`"month"`), and optional `order` (`"desc" | "asc"`, default `"desc"`). Bundle validation SHALL
fail closed on invalid fields or enum values. The Source SHALL compose with `fieldFilters` and
`entityFilter` using only domain-agnostic identifiers.

#### Scenario: Reject non-date field at plugin load

- **WHEN** a plugin declares a `date-histogram` Source whose `dateField` references a `Type: "text"` Media field
- **THEN** bundle validation rejects the declaration with an error naming the invalid field

#### Scenario: Multi-domain reuse without Core domain vocabulary

- **WHEN** a music plugin binds `date-histogram` to `release-date` (`granularity: "year"`) and a film plugin binds `date-histogram` to `release-date` or `air-date`
- **THEN** both bundles validate and serve histograms through the same generic Core Source with zero domain-specific schema or code

### Requirement: Date-histogram buckets on the UTC calendar

Core SHALL expose a histogram read returning buckets in browse order, each with `key`, `offset`
(of its first item in the filtered, sorted set) and `count`. Keys SHALL be `YYYY`, `YYYY-MM` or
`YYYY-MM-DD` per granularity and SHALL be computed on the UTC calendar, never the server or client
zone.

#### Scenario: Buckets follow the UTC calendar

- **WHEN** an item is dated 2019-12-31T23:30-01:00 (00:30 UTC on 2020-01-01) at `month` granularity
- **THEN** it falls in the `2020-01` bucket, the same on every client

### Requirement: Date-histogram bucket membership

A bucket with no visible item SHALL NOT be reported (no zero-count buckets). Items without a value
for the field SHALL open no bucket and sort after every dated item in both directions. Counts and
offsets SHALL be computed after Profile, Library, Reveal, Restrictions, access grant, and
certification filtering.

#### Scenario: Empty months are omitted

- **WHEN** a Library has dated items in January 2019 and March 2019 only
- **THEN** the histogram has `2019-01` and `2019-03` buckets and no `2019-02` bucket

#### Scenario: Restricted Media excluded from bucket counts

- **WHEN** a Library contains dated Media in an unrevealed or restricted scope
- **THEN** those items contribute to no bucket's `count` or `offset` for an unrevealed caller

### Requirement: Date-histogram seek

A `seek` naming a `YYYY`, `YYYY-MM` or `YYYY-MM-DD` key SHALL report the `offset` the read starts
at: the first bucket the key names or contains, otherwise the next bucket in browse order,
otherwise the last bucket. An empty histogram SHALL seek to offset 0. A read without `seek` SHALL
report the requested offset.

#### Scenario: Seek to a missing month

- **WHEN** a client seeks `2019-02` on a descending histogram holding `2019-03` and `2019-01`
- **THEN** the read starts at the first item of `2019-01`

### Requirement: Declarative index-rail Section presentation hint

Core SHALL allow an optional `IndexRail` hint on `"grid"` and `"list"` Sections with `mode`
(`"date-histogram"`), a validated `date-histogram` `source`, and optional `groupHeaders`
(`"none" | "year" | "month" | "day"`, default `"month"`). Core SHALL reject `IndexRail` on other
Section kinds and SHALL register `"section-index-rail"` in the rendering-capability vocabulary.
Clients without `indexRail` support SHALL ignore the hint and render the paired Section normally.

#### Scenario: Reject index-rail on non-grid/list Section

- **WHEN** a plugin attaches `IndexRail` to a `hero` or `shelf` Section
- **THEN** bundle validation fails closed

#### Scenario: Graceful degradation on older clients

- **WHEN** a client that does not advertise `section-index-rail` receives a `grid` Section carrying `indexRail`
- **THEN** the client ignores `indexRail` and renders the `grid` Section normally

### Requirement: Generic geo-cluster map Source vocabulary

Core SHALL support a `"map"` Source kind with required `latField` and `lonField` (declared
`Type: "number"` Media fields) composing with `fieldFilters` and `entityFilter`. Spatial cluster
queries SHALL accept viewport bounds and zoom `[0, 22]`, return deterministic clusters strictly
after Profile, Library, Reveal, Restrictions, and certification filtering, suppress the map when
zero visible geotagged items exist, and make zero outbound network requests.

#### Scenario: Suppress map when Library has no visible geotagged items

- **WHEN** a caller queries a `map` Source for a Library whose visible items have no valid `(latField, lonField)` values
- **THEN** Core returns zero clusters and does not disclose whether restricted or unrevealed items carry coordinates

#### Scenario: Reject undeclared coordinate fields

- **WHEN** a plugin declares a `map` Source whose `latField` or `lonField` is missing or not a declared `Type: "number"` Media field
- **THEN** bundle validation fails closed

### Requirement: Sensitive date field refused

A date field declared Sensitive SHALL be refused as a histogram or sort field.

#### Scenario: Sensitive field

- **WHEN** a client asks for a date-field histogram over a Sensitive field
- **THEN** Core refuses the read
