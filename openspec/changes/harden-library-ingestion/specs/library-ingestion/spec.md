## ADDED Requirements

### Requirement: Private photo delivery

When metadata stripping is enabled, Core SHALL refuse delivery and export if it cannot safely strip the source.

#### Scenario: Unsupported photo format

- **WHEN** a client requests an unstrippable photo with stripping enabled
- **THEN** delivery returns 404 and export refuses the original bytes

### Requirement: Scan reconciliation

Core SHALL guard against missing mounts per device and batch unchanged file observations.

#### Scenario: One nested device disappears

- **WHEN** all previously present files on a distinct nested device go unseen
- **THEN** the scan skips the missing pass even if most files under the root remain visible
- **AND** it does so whether the mount folder is empty, gone, a dangling symlink or holds other files

#### Scenario: Files deleted from a mounted device

- **WHEN** the unseen files' device is still mounted with content, or the scan finds its other files on a new device number
- **THEN** the missing pass runs, subject to the ratio guards

### Requirement: Automatic identification

Core SHALL keep automatic hints separate from operator pins and defer near ties with a default score margin of 0.05.

#### Scenario: Ambiguous candidates

- **WHEN** the two leading candidates differ by 0.03
- **THEN** the scan leaves the choice for operator review

### Requirement: Local artwork overlays

Core SHALL import eligible logo, clearlogo, clearart, disc, discart and banner sidecars into existing slots.

#### Scenario: Transparent logo

- **WHEN** a matching clearlogo PNG has transparent pixels
- **THEN** the logo slot preserves transparency

### Requirement: Plugin revocation freshness

Core SHALL reject rollback and invalid signatures and limit stale revocation use during network outages to 24 hours.

#### Scenario: Invalid signature

- **WHEN** a fetched revocation list has an invalid signature
- **THEN** Core refuses to trust it even if cached data is available

### Requirement: Guest parser and extension data

Core SHALL pass bounded parse context, consume text and typed fields from matched guests and honor the requested extension point.

#### Scenario: A guest asks for a specific point

- **WHEN** a guest lists extensions with an extension point ID
- **THEN** only bindings at that point are returned

### Requirement: Bounded child listings

Core SHALL fetch successive offsets for a flat paginated listing, stopping at a short page or the configured item bound.

#### Scenario: The first page fills

- **WHEN** the first page contains 100 rows and the listing permits 200
- **THEN** Core requests offset 100 and returns at most 200 rows

### Requirement: Incomplete local metadata

Core SHALL keep previously imported metadata and relations when a sidecar parse reports partial input.

#### Scenario: Interrupted write

- **WHEN** the parser recovers only the first part of a sidecar
- **THEN** the scan leaves its previous signature and credits intact for retry

### Requirement: Resolve external identifiers in manual identification

Core SHALL allow declared identifier lookups to produce a scraper-native candidate for manual review without creating an automatic match.

#### Scenario: A provider resolves a different record key

- **WHEN** a search by parsed identifier resolves to a provider record
- **THEN** the returned candidate uses the record key for subsequent lookup and refresh

### Requirement: Automatic identifier resolution

Without a scorer, Core SHALL only attempt declared record-ID lookups for an explicitly automatic bundle carrying a valid parser hint. It SHALL respect operator pins, optional credentials and queue-only policy and SHALL never fall back to automatic text search without a scorer.

#### Scenario: Explicit opt-in

- **WHEN** the bundle explicitly requests automatic identification and the selected provider resolves the hint
- **THEN** Core looks up and persists the provider-native record ID without pinning the match

### Requirement: Aggregate play import

Core SHALL aggregate positive play counts without expanding rows, treat zero as one legacy play and reject negative counts and overflowing totals.

#### Scenario: Repeated import

- **WHEN** an operator imports the same aggregate history twice
- **THEN** the projected count remains the source total and the last play never moves backwards

### Requirement: Hydration evidence

Core SHALL retain per-credit identifiers, track contributor identifiers and content advisories separately from numeric ratings.

#### Scenario: Missing first identifier

- **WHEN** only the second credit has a valid identifier
- **THEN** only that credit receives the identifier

### Requirement: Conditional scalar extraction

Core SHALL permit a scalar path to test a root object before reading its fields.

#### Scenario: Absent flag

- **WHEN** a required root predicate is missing
- **THEN** no artwork URL is generated from that path
