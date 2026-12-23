## ADDED Requirements
### Requirement: Shared video player
The Viewer SHALL use the same full-window video controls across servers and keep playback bound to the chosen server.
#### Scenario: Play a shared copy
- **WHEN** the Viewer selects a remote video
- **THEN** the Beamfall video transport fills the viewer, uses the selected stream and returns to the original context on Back
#### Scenario: Access ends
- **WHEN** authorization ends or playback closes
- **THEN** the Viewer releases the shared stream without starting a local copy
