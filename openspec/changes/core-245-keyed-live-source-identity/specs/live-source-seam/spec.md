## MODIFIED Requirements

### Requirement: Live Source storage

Core SHALL store each Live Source as a file-less Media flagged live in its live Library, keyed by a
stable opaque identifier produced at the Core trust boundary with a domain-separated secret-keyed
construction. Its scope SHALL bind the server identity, Library, plugin/provider identity and
source-key schema version as well as the provider's opaque Live Source key. The projected identifier
SHALL NOT let a party that knows the public scope values verify candidate provider keys offline.
Core SHALL store the opaque locator, display number, artwork address and concurrent-tune limit.
Each ingest SHALL replace the Library's lineup and Schedule Slots in one transaction, trash Live
Sources that left the lineup, and prune slots that ended before the rolling window.

#### Scenario: Enumerable provider key

- **WHEN** an observer enumerates candidate low-entropy provider keys with every public scope value
- **THEN** the projected Media identifier supplies no offline equality oracle without the server's protected identity key

#### Scenario: Scope isolation

- **WHEN** two servers, Libraries, or plugins ingest the same provider key
- **THEN** their projected identifiers are unlinkable

#### Scenario: Live Source leaves the lineup

- **WHEN** an ingest omits a Live Source the previous ingest stored
- **THEN** its Media is trashed and its Schedule Slots are removed

### Requirement: Live Source identity material

Core SHALL generate the Live Source identity key from at least 256 bits of cryptographic randomness,
store it only in an owner-only secret file, and bind it to a random stable server scope recorded in
the catalog. The secret SHALL be included in an encrypted operational Backup Set and SHALL never be
logged, returned through an API, or included in an unencrypted diagnostic. Missing material MAY be
created only before any keyed Live Source identity exists. Missing, malformed, weak,
group/other-accessible, wrong-scope, duplicate-version, or unsupported-version material SHALL fail
ingest closed with a fixed redacted error and no unkeyed fallback.

#### Scenario: First concurrent ingest

- **WHEN** concurrent first ingests need identity material
- **THEN** exactly one server scope and one strong key generation are committed and both ingests derive the same identity

#### Scenario: Partial restore

- **WHEN** a catalog with keyed Live Source aliases is restored without its protected key file, or a key file belongs to another server scope
- **THEN** Live Source ingest is refused without changing the lineup or revealing key material

#### Scenario: Complete restore

- **WHEN** a verified encrypted Backup Set restores the catalog scope and protected key file together
- **THEN** repeat ingest preserves every projected Live Source identifier

### Requirement: Live Source identity rotation

Core SHALL version Live Source identity keys and admit at most one previous generation. During
rotation, ingest SHALL resolve both active and previous aliases and bind a previous match to the
active generation without changing its canonical Media ID. A bounded migration SHALL add active
aliases to existing Live Sources. Rollback before retirement SHALL swap the active and previous
generations without changing canonical Media IDs. Retirement SHALL be refused until every Live
Source has an active alias, then remove the previous key and its aliases. Identity collisions or
cross-scope bindings SHALL fail closed.

#### Scenario: Bounded migration

- **WHEN** an operator requests migration with a row limit
- **THEN** Core processes at most that many Live Sources and reports whether more remain

#### Scenario: Rotation preserves dependent state

- **WHEN** a Live Source with progress, a grant, references, or cached state is migrated, rolled back, or retired
- **THEN** its canonical Media ID does not change and the dependent state remains attached

#### Scenario: Premature retirement

- **WHEN** any Live Source lacks an alias for the active generation
- **THEN** retirement is refused and the previous key remains usable

#### Scenario: Retired generation

- **WHEN** every Live Source has an active alias and the previous generation is retired
- **THEN** the previous secret and aliases are removed and rollback to it is refused
