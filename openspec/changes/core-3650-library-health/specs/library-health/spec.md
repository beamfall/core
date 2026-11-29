## ADDED Requirements

### Requirement: Operators can review actionable library health issues

The server SHALL expose one admin-session-only query returning a bounded page of issues of the selected kind and counts for all four kinds for the requested plugin. The query SHALL honor Library visibility, use indexed catalog reads, and retain only the requested page of issue rows in application memory.

#### Scenario: Catalog exclusions and refusal state

- **WHEN** the query computes counts and pages
- **THEN** it excludes encrypted Libraries, trashed Media and Extras
- **AND** refusals come from pending scan-origin Unmatched records with no attached Media or active source-record suppression

#### Scenario: Review audiobook issues

- **WHEN** an operator opens the Audiobook Health page in the Console
- **THEN** filter chips show counts for missing covers, unmatched books, scan refusals and suspected split books
- **AND** each row displays its title, available cover and author, issue and a direct link to its applicable artwork, match, refusal review or item edit tool
- **AND** a completed rescan refreshes counts and the selected issue page

#### Scenario: A possible split is corroborated by neighboring Parts

- **WHEN** distinct single-file Media in one Library and folder have the same nonempty title stem, compared without ASCII case and trailing spaces or hyphens, followed by an explicit `Part N` suffix that forms a unique consecutive sequence starting at 1
- **THEN** the Console can flag each as a suspected split
- **AND** the heuristic excludes items with multiple recorded files across Parts or Versions, items without an available file or the explicit title suffix, gaps, repeated ordinals and singleton groups
- **AND** the view does not regroup items automatically

### Requirement: File suppression provenance stays within its Library

New file suppressions SHALL name a visible Unmatched Record and store their provenance on that record's Library plane. Individual resets SHALL require the same record identity.

#### Scenario: Older suppressions have no owning record

- **WHEN** a matching check encounters a legacy catalog file suppression with no record ID
- **THEN** it still suppresses the matching fingerprint
- **AND** the row stays unowned even when a record has the same source path or a new suppression uses the same fingerprint
- **AND** no Library list, count, or resolver exposes its provenance or targets it for an individual reset
