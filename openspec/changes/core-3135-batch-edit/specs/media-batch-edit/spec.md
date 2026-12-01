## ADDED Requirements

### Requirement: Per-item batch edit preview

The server SHALL offer a manager-gated `batchEditPreview(edits)` query taking a list of
`{mediaID, field, value}` edits. It SHALL return, per Media in first-seen order, the old and new
values or a problem code, and it SHALL write nothing.

#### Scenario: Preview of many rows

- **WHEN** a manager previews 200 Media with different titles and artists
- **THEN** each row returns its own diff and no Media changes

#### Scenario: Undeclared field

- **WHEN** an edit names a field the item's plugin does not declare
- **THEN** that row reports `unknown-field` and the other rows still preview

### Requirement: Per-item batch edit apply at the manual tier

The server SHALL offer a manager-gated `batchEditApply(edits)` mutation that writes each
admissible row at the manual tier in one transaction, records an undoable `bulk-edit` batch, and
reports problem rows without writing them. Batches SHALL be limited to 500 Media.

#### Scenario: Rescan keeps manual values

- **WHEN** a manager applies batch edits and the library is rescanned
- **THEN** the applied values stay

#### Scenario: Invalid row fails alone

- **WHEN** one row carries a value that does not parse as the declared type
- **THEN** that row reports `invalid-value` and the other rows are written

#### Scenario: Viewer refused

- **WHEN** a viewer calls `batchEditApply`
- **THEN** the request is refused and nothing is written
