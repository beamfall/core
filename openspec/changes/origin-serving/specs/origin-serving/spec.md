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
