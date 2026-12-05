## ADDED Requirements

### Requirement: Interactive search work is bounded before dispatch

Every internet-facing interactive search surface SHALL trim its query and reject text longer than
200 Unicode characters before FTS construction, fuzzy ranking, semantic embedding, metadata
identification, plugin or directory dispatch. The bound SHALL cover media titles, Entity titles
and declared searchable fields, including performer, studio and category-style Entity kinds.

#### Scenario: Oversized global search

- **WHEN** a client supplies more than 200 Unicode characters to media, Entity, combined keyword
  or semantic search
- **THEN** the server returns an invalid-input error without running the search backend

#### Scenario: Oversized operator metadata search

- **WHEN** a manager supplies more than 200 Unicode characters to an Entity picker for a
  performer, studio, category or any other plugin-declared kind
- **THEN** the server returns an invalid-input error without querying the catalog

#### Scenario: Oversized delegated search

- **WHEN** a client supplies more than 200 Unicode characters to metadata identification,
  feed-directory, party-guest or upload-target search
- **THEN** the server returns an invalid-input error without calling the delegated searcher

#### Scenario: Multibyte query at the boundary

- **WHEN** an interactive query contains exactly 200 multibyte Unicode characters
- **THEN** the query is admitted because the budget counts characters rather than encoded bytes
