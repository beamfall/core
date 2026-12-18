# plugin-registry Specification

## Purpose

Bind signed plugin packages to their source and license evidence and establish the official registry trust roots for Beamfall releases.

## Requirements

### Requirement: Signed plugin publication
The publisher SHALL bind source repository and revision, source archive,
notice and provenance digests to each artifact. Only explicit test mode MAY
synthesize evidence. Release binaries SHALL seed the official endpoint from
pinned public roots without trusting the test key.

#### Scenario: Missing evidence
- **WHEN** a package lacks publication metadata outside test mode
- **THEN** the builder fails without publishing its catalog

#### Scenario: Reviewed package
- **WHEN** the publisher supplies distinct source, notice and provenance inputs
- **THEN** the verified catalog carries their respective hashes

#### Scenario: Bootstrap
- **WHEN** a release starts before any packages are approved
- **THEN** it can verify an explicitly empty signed official catalog

### Requirement: Official catalog compatibility
Core SHALL use the expanded signed index for the official Store, including previously saved default sources. Custom servers SHALL keep their configured endpoints. The repository builder SHALL keep its schema 2 output compatible with existing consumers.

#### Scenario: Older and newer servers
- **WHEN** a newly admitted official ID would invalidate the older index
- **THEN** newer servers read the expanded index and older servers can still verify their original index

#### Scenario: Community registry
- **WHEN** a custom registry uses its default catalog path
- **THEN** Core keeps the standard schema 2 path and applies its existing trust policy

### Requirement: Bounded Store refresh
The Store SHALL limit catalog refresh network waits to ten seconds per registry and twenty seconds in total, respecting shorter caller deadlines. A timeout SHALL leave installed packages unchanged and SHALL NOT advertise updates from stale entries.

#### Scenario: A registry stalls and recovers
- **GIVEN** the Store has verified and cached a signed catalog
- **WHEN** the registry stalls during refresh
- **THEN** the Store returns the verified cached entries marked stale
- **AND** a subsequent refresh can offer updates from a fresh verified catalog

#### Scenario: Several registries stall
- **WHEN** multiple registries stall in a single refresh
- **THEN** their network waits share the overall deadline
- **AND** no timeout makes an unverified entry available

### Requirement: Bounded registry connection attempts
The registry transport SHALL bound resolution and all connection attempts by the earlier of the request deadline and the connection timeout. It SHALL validate all resolved addresses before connecting and divide the remaining connection time among remaining addresses in resolver order.

#### Scenario: A stalled first address has a reachable fallback
- **WHEN** the first validated address consumes its share of the connection budget
- **THEN** the transport attempts the next validated address within the original budget

#### Scenario: A blocked address accompanies a reachable one
- **WHEN** resolution includes a blocked address
- **THEN** the transport rejects the request before opening any connection

#### Scenario: First refresh times out
- **WHEN** a Store without a cached catalog times out and the operator retries
- **THEN** the Store verifies the new catalog with the original trust configuration
