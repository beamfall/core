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
