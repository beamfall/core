## ADDED Requirements

### Requirement: Temporary local Viewer setup
An administrator SHALL be able to open local Viewer enrollment for one hour, see its expiry and end it early without changing permanent auto-join. Core SHALL apply existing Viewer role, network, owner, pairing policy, rate and audit checks.

#### Scenario: Set up several devices
- **WHEN** a user selects the join action on each eligible device during setup
- **THEN** each receives its own Viewer enrollment without code entry or individual administrator approval

#### Scenario: Window closes
- **WHEN** the hour ends, Core restarts or the administrator ends setup
- **THEN** uncollected temporary approvals cannot issue credentials, even after another window opens
- **AND** enrolled devices stay enrolled and new requests follow normal policy
