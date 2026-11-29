## ADDED Requirements

### Requirement: Operators can review actionable library health issues

The server SHALL expose one admin-session-only query returning a bounded page of issues of the selected kind and counts for all four kinds for the requested plugin. The query SHALL honor Library visibility and exclude encrypted Libraries, trashed Media and Extras. The query SHALL use indexed catalog reads and keep memory bounded by its page size. Scan refusals SHALL reuse pending scan-origin Unmatched records created before a Media was attached.

#### Scenario: Review audiobook issues

- **WHEN** an operator opens the Audiobook Health page in the Console
- **THEN** filter chips show counts for missing covers, unmatched books, scan refusals and suspected split books
- **AND** each row displays its title, available cover and author, issue and a direct link to its applicable artwork, match, refusal review or item edit tool
- **AND** a completed rescan refreshes counts and the selected issue page

#### Scenario: A possible split is corroborated by neighboring Parts

- **WHEN** distinct single-file Media in one Library and folder have the same nonempty title stem followed by an explicit `Part N` suffix that forms a unique consecutive sequence starting at 1
- **THEN** the Console can flag each as a suspected split
- **AND** the heuristic excludes items with multiple recorded files across Parts or Versions, available files without such a suffix, gaps, repeated ordinals and singleton groups
- **AND** the view does not regroup items automatically
