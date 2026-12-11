## ADDED Requirements

### Requirement: Surface-attributable proofs

`featurecheck` SHALL credit a `feature:<id>` marker only when it appears in a test source, and
SHALL count a cell as proven only when the proof is attributable to that surface: the marker is
scoped with `@<surface>[,<surface>...]`, the test lives under a directory mapped to the surface,
or the repo serves a single surface. A proof shared across surfaces SHALL NOT prove a cell, and
`featurecheck` SHALL list cells proven only by shared proofs as SHARED-ONLY.

#### Scenario: Scoped marker

- **WHEN** a shared Apple test carries `feature:search-keyword@tvos`
- **THEN** the cell `search-keyword @ tvos` is proven and no other Apple surface is credited

#### Scenario: Surface directory

- **WHEN** a test under `Tests/BeamfallTVTests/` carries an unscoped marker
- **THEN** only the tvos cell is proven

#### Scenario: Shared-only proof reported

- **WHEN** an unscoped marker sits in a test shared by several surfaces and no other proof exists
- **THEN** the cells stay missing and are listed under SHARED-ONLY

#### Scenario: Non-test source ignored

- **WHEN** a marker appears in application code or under a build output directory
- **THEN** it credits no cell

#### Scenario: UI kit root is credit-only

- **WHEN** only a UI-kit repo (beamfall-apple-ui, beamfall-android-ui) is present for a surface
- **THEN** its proofs are not enough to make that surface assessable
