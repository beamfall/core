## MODIFIED Requirements

### Requirement: Live Source storage

Core SHALL store each Live Source as a file-less live Media with a stable, domain-separated keyed
identifier bound to the server, Library, plugin/provider, source-key schema and provider key. The
identifier SHALL NOT verify provider-key guesses from public inputs. Core SHALL store its locator,
display fields and tune limit. Ingest SHALL atomically replace the lineup and slots, trash departed
sources, and prune slots before the rolling window.

#### Scenario: Enumerable provider key

- **WHEN** an observer enumerates candidate low-entropy provider keys with every public scope value
- **THEN** the projected Media identifier supplies no offline equality oracle without the server's protected identity key

#### Scenario: Scope isolation

- **WHEN** two servers, Libraries, or plugins ingest the same provider key
- **THEN** their projected identifiers are unlinkable

#### Scenario: Live Source leaves the lineup

- **WHEN** an ingest omits a Live Source the previous ingest stored
- **THEN** its Media is trashed and its Schedule Slots are removed

## ADDED Requirements

### Requirement: Live Source identity material

Core SHALL generate the Live Source identity key from at least 256 bits of cryptographic randomness,
store it only in an owner-only secret file, and bind it to a random stable server scope recorded in
the catalog. A constant-size catalog verifier SHALL detect substituted protected keys without
scanning provider inputs. Encrypted Backup Sets SHALL include it. Core SHALL NOT log, return, or
diagnose with the secret or provider input.

#### Scenario: First concurrent ingest

- **WHEN** concurrent first ingests need identity material
- **THEN** exactly one server scope and one strong key generation are committed and both ingests derive the same identity

#### Scenario: Complete restore

- **WHEN** a verified encrypted Backup Set restores the catalog scope and protected key file together
- **THEN** repeat ingest preserves every projected Live Source identifier

### Requirement: Live Source identity material fails closed

Core MAY create missing material only before any keyed Live Source identity exists. Missing,
malformed, weak, group/other-accessible, wrong-scope, duplicate-version, or unsupported-version
material SHALL fail ingest with one fixed redacted error and no unkeyed fallback.

#### Scenario: Partial restore

- **WHEN** a catalog with keyed Live Source aliases is restored without its protected key file, or a key file belongs to another server scope
- **THEN** Live Source ingest is refused without changing the lineup or revealing key material

#### Scenario: Malformed protected material

- **WHEN** the protected file is malformed, weak, insecurely accessible, or has an invalid scope or version
- **THEN** Live Source ingest is refused with the same fixed redacted error

### Requirement: Live Source identity rotation

Core SHALL version Live Source identity keys and admit at most one previous generation. During
rotation, ingest SHALL resolve both active and previous aliases and bind a previous match to the
active generation without changing its canonical Media ID. Identity collisions and cross-scope
bindings SHALL fail closed.

#### Scenario: Dual-read re-identification

- **WHEN** ingest resolves a Live Source through its previous-generation alias
- **THEN** Core adds the active alias while preserving the canonical Media ID

### Requirement: Bounded Live Source identity migration

Migration SHALL add aliases through a durable Media-ID cursor and read at most the requested batch
plus one lookahead regardless of catalog size. After rollback it SHALL continue the newer
generation's cursor so roll-forward remains possible.

#### Scenario: Bounded migration

- **WHEN** an operator requests migration with a row limit
- **THEN** Core processes at most that many Live Sources and reports whether more remain

#### Scenario: Rotation preserves dependent state

- **WHEN** a Live Source with progress, a grant, references, or cached state is migrated, rolled back, or retired
- **THEN** its canonical Media ID does not change and the dependent state remains attached

### Requirement: Live Source identity rollback and retirement

Before retirement, Core SHALL roll back by swapping active and previous generations without
changing Media IDs. Retirement SHALL require every Live Source to have an active alias, then remove
the previous key and aliases. A retired generation SHALL NOT be recoverable except from backup.

#### Scenario: Premature retirement

- **WHEN** any Live Source lacks an alias for the active generation
- **THEN** retirement is refused and the previous key remains usable

#### Scenario: Retired generation

- **WHEN** every Live Source has an active alias and the previous generation is retired
- **THEN** the previous secret and aliases are removed and rollback to it is refused

#### Scenario: Crash between retirement durability boundaries

- **WHEN** retirement durably removes the previous secret but crashes before its catalog deletion commits
- **THEN** the next rotation atomically discards the unreachable generation's stale aliases before reusing its version
