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
