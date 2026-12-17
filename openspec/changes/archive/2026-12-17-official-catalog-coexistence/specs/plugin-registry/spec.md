## ADDED Requirements

### Requirement: Official catalog compatibility
Core SHALL use the expanded signed index for the official Store, including previously saved default sources. Custom servers SHALL keep their configured endpoints. The repository builder SHALL keep its schema 2 output compatible with existing consumers.

#### Scenario: Older and newer servers
- **WHEN** a newly admitted official ID would invalidate the older index
- **THEN** newer servers read the expanded index and older servers can still verify their original index

#### Scenario: Community registry
- **WHEN** a custom registry uses its default catalog path
- **THEN** Core keeps the standard schema 2 path and applies its existing trust policy
