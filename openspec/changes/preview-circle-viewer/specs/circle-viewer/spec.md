## ADDED Requirements
### Requirement: Browse authorized sources together
The Viewer SHALL show live results from both servers, identify the source by name and avatar and keep each source playable independently.
#### Scenario: Both servers hold the same item
- **WHEN** a search returns identical content IDs
- **THEN** the viewer can choose either source for playback
#### Scenario: The remote server is offline
- **WHEN** the remote catalog is unavailable
- **THEN** local results remain usable
### Requirement: Enforce owner policy
The adapter SHALL require a bound guest and owner authorization before disclosing media.
#### Scenario: A grant is withdrawn
- **WHEN** the server refuses authorization
- **THEN** catalog and playback access fail closed for that source
