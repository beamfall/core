## ADDED Requirements

### Requirement: The transport offers listening modes directly

When the listening mode control is available in the audio transport, the web player SHALL show the three named modes together, indicate the active mode visually and programmatically, and allow direct selection by pointer or keyboard. Switching modes SHALL retain the track and its playback position.

#### Scenario: Switching modes during playback

- **WHEN** the listener chooses Ambient from Artwork
- **THEN** Ambient becomes the active choice and the other modes remain available

#### Scenario: Returning to a visual

- **WHEN** the listener switches from a selected visual to Artwork and back to Visualizer
- **THEN** the last visual is restored and the previous and next visual controls are available

#### Scenario: Visuals are unavailable

- **WHEN** the device cannot render the visualizer
- **THEN** the transport omits the listening mode controls
