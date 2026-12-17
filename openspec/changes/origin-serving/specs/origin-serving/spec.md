## ADDED Requirements
### Requirement: Read-only satellite
An attached node SHALL open an outbound mutually authenticated connection to its pinned main and serve only selected regular media under its root.

#### Scenario: Playback
- **WHEN** an authorized main requests an indexed byte range
- **THEN** the node returns only those bytes without receiving client credentials

#### Scenario: Loss of authority
- **WHEN** a node disconnects or its binding is revoked
- **THEN** the main refuses byte delivery and preserves its catalog

### Requirement: Single catalog
The main SHALL bind the index to an operator-selected library and enforce normal playback grants before proxying a range.

#### Scenario: Incorrect identity
- **WHEN** either certificate does not match its confirmed pin
- **THEN** neither index publication nor playback succeeds

### Requirement: Private host status
A supervised local Core instance SHALL report encoder capabilities and scan outcomes only to the opt-in inherited native event pipe. Sending SHALL NOT delay a scan or include content, paths, or callable identifiers.

#### Scenario: Scan attempt
- **WHEN** a local scan handler finishes or fails
- **THEN** the host may receive a fixed outcome byte, excluding yields and cancellations

#### Scenario: Standalone
- **WHEN** the native event pipe is absent
- **THEN** server behavior remains unchanged

### Requirement: Local hardware and folder integration
Core SHALL expose the selected VideoToolbox or software encoder result to its private Mac host. Setup and Console SHALL mark library root fields for native folder selection without changing web-only operation.

#### Scenario: Local media
- **WHEN** a user explicitly selects a folder for a local library
- **THEN** the host can populate the library root input without submitting it or granting remote access

### Requirement: Bound satellite lifecycle
A bound node SHALL retain its identity through operator-approved build changes and SHALL remain revocable. The main SHALL verify the staged distribution, leaf and both confirmed pins before accepting a changed build.

#### Scenario: Revoked satellite
- **WHEN** a bound node is revoked
- **THEN** its library remains bound and no build update or rescan restores access

### Requirement: Live satellite index
The worker SHALL support an explicit rescan over the authenticated connection without replacing an unchanged open stream. The main SHALL validate stream inventory and publish normal media events only after the complete batch commits.

#### Scenario: Rescan
- **WHEN** the operator requests a refresh while the worker is connected
- **THEN** new files and updated track capabilities are available after commit and a failed scan preserves the last usable index
