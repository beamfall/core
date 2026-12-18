## ADDED Requirements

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
