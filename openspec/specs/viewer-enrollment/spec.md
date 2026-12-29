# viewer-enrollment Specification

## Purpose

Define when a Viewer on the local network may join without an administrator, so a new device waits
for approval unless the administrator has chosen otherwise.

## Requirements

### Requirement: LAN Viewer auto-join requires explicit opt-in
Core SHALL require administrator approval for device-initiated LAN Viewer requests unless the administrator has explicitly enabled LAN Viewer auto-join and all existing eligibility checks pass.

#### Scenario: No saved choice
- **WHEN** an eligible LAN Viewer requests access on a new or upgraded server with no saved preference
- **THEN** the request stays pending and polling returns no credentials until approved
- **AND** valid single-use pairing codes remain available under the existing pairing policy

#### Scenario: Saved preference
- **WHEN** Core reads a saved LAN Viewer auto-join preference
- **THEN** it honors both enabled and disabled choices without changing enrolled devices
- **AND** relayed requests and manager requests remain ineligible for automatic approval

### Requirement: Temporary local Viewer setup
An administrator SHALL be able to open local Viewer enrollment for one hour, see its expiry and end it early without changing permanent auto-join. Core SHALL apply existing Viewer role, network, owner, pairing policy, rate and audit checks.

#### Scenario: Set up several devices
- **WHEN** a user selects the join action on each eligible device during setup
- **THEN** each receives its own Viewer enrollment without code entry or individual administrator approval

#### Scenario: Window closes
- **WHEN** the hour ends, Core restarts or the administrator ends setup
- **THEN** uncollected temporary approvals cannot issue credentials, even after another window opens
- **AND** enrolled devices stay enrolled and new requests follow normal policy
