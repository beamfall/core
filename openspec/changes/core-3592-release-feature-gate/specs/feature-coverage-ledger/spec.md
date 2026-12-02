## ADDED Requirements

### Requirement: Release progress report

`featurecheck -release X.Y -report` SHALL print, for every surface, the number of cells whose
`release:` version is at or before X.Y, how many are proven, how many are missing with a ticket and
how many are missing with no ticket, then list the missing cells grouped by surface and area with
their tickets, and SHALL exit 0 when cells are unproven. A cell whose target root is absent counts as
missing. `-report` without `-release` SHALL exit 2.

#### Scenario: Progress with unproven cells

- **WHEN** a feature has `release: {tvos: "1.0"}`, no tvOS proof and a ticket for tvOS, and
  `-release 1.0 -report` runs
- **THEN** the tvOS row counts one targeted and one missing-with-ticket cell, the cell is listed
  under tvOS and its area with the ticket, and the exit code is 0

#### Scenario: Strict exit without the report flag

- **WHEN** the same registry is checked with `-release 1.0` only
- **THEN** `featurecheck` exits 1 and names the cell

### Requirement: Release progress JSON

`featurecheck -release X.Y -json` SHALL write one JSON document to stdout with `schemaVersion`,
`release`, a `generated` UTC timestamp, a `surfaces` array of per-surface totals and a `cells` array
of `{feature, area, surface, release, status, ticket}` records, where `status` is `proven`, `missing`
or `unassessable`, and SHALL exit 0 when cells are unproven.

#### Scenario: Machine-readable progress

- **WHEN** `-release 1.0 -json` runs
- **THEN** stdout is valid JSON whose surface totals equal the counts of its cells

### Requirement: Release ratchet

When the coverage ratchet file has a `release` section, `featurecheck -ratchet` SHALL fail when a
surface's proven cells for that release fall below its `minProven` floor, or its missing cells with no
ticket exceed its `maxUnticketedMissing` ceiling. A surface with release cells and no entry SHALL have
floor 0 and ceiling 0, and a floor SHALL be skipped for a surface whose target root is absent.

#### Scenario: Floor drops

- **WHEN** a surface's proven release cells fall below its recorded floor
- **THEN** the ratchet fails and names the surface

#### Scenario: Unfinished work does not fail the ratchet

- **WHEN** release cells are unproven but proven counts are at or above their floors and unticketed
  missing counts are at or below their ceilings
- **THEN** the ratchet passes

### Requirement: Recording the release ratchet

`featurecheck -release X.Y -record-release-ratchet FILE` SHALL rewrite the `release` section of FILE
from the measured counts, SHALL run only when invoked explicitly, and SHALL refuse while a surface
carrying release cells has an absent target root.

#### Scenario: Recording with a sibling repo absent

- **WHEN** a surface has release cells and its target root is absent
- **THEN** the record command exits non-zero and leaves FILE unchanged

### Requirement: Release cut target

`make release-feature-gate RELEASE=X.Y` SHALL run the strict `featurecheck -release X.Y` check, and
SHALL NOT be a step of `make gate`.

#### Scenario: Cut with unproven cells

- **WHEN** a cell targeted at the release is unproven
- **THEN** `make release-feature-gate RELEASE=X.Y` fails
