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
