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
