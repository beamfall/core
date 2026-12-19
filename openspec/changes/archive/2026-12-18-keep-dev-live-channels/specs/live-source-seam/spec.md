## ADDED Requirements

### Requirement: Development channel continuity

Development builds with the Live TV fixture enabled SHALL serve stations 101–103 in the existing Live TV Dev library through normal viewer authorization. The guide and playout SHALL share one schedule, and only the development provider SHALL access the private playout socket.

#### Scenario: Existing development server is upgraded

- **WHEN** an operator replaces the development image and retains the catalog and playout service
- **THEN** the existing library, grants and station identities remain stable, guide refresh continues and all three stations can tune without a source patch

#### Scenario: Fresh development catalog

- **WHEN** development setup provisions the fixture for an existing owner
- **THEN** the owner receives one library and no other profile receives a new grant

#### Scenario: Library removed

- **WHEN** a development server starts after its owner removed the fixture
- **THEN** startup succeeds without recreating the removed library

#### Scenario: Regular distribution

- **WHEN** Core is built normally or for App Store distribution
- **THEN** its binary excludes the fixture provider, addresses and playout service
