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

### Requirement: Date-histogram bucket projection and seek cursor

Core SHALL expose a histogram read returning ordered non-empty UTC buckets (`bucketKey`, `start`,
`end`, `count`, `cumulativeOffset`, `firstCursor`), `totalCount`, and `undatedCount`. `sourceItems`
SHALL accept `seekBucket` or `cursor` (`firstCursor`) to jump to the bucket's first visible item in
`(dateField, media_id)` order. All counts, offsets, and cursors SHALL be computed after Profile,
Library, Reveal, Restrictions, access grant, and certification filtering.

#### Scenario: Seek to bucket returns first visible item

- **WHEN** a client reads a `date-histogram` for a Library and passes a bucket's `firstCursor` or `bucketKey` to `sourceItems`
- **THEN** `sourceItems` returns a page starting at the first visible Media item in that bucket

#### Scenario: Restricted Media excluded from bucket counts

- **WHEN** a Library contains dated Media in an unrevealed or restricted scope
- **THEN** those items contribute neither to any bucket's `count`, `totalCount`, `undatedCount`, nor to bucket existence for an unrevealed caller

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
