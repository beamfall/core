## ADDED Requirements

### Requirement: Try a library channel
The development viewer SHALL offer a clock-based schedule from a selected visible library and play through the authenticated Beamfall player without changing the saved queue or watch history.

#### Scenario: Join live
- **WHEN** a viewer tunes a channel
- **THEN** the viewer reloads authorized items, excludes locked or untimed items and starts the current programme at the live offset

#### Scenario: Change identity
- **WHEN** the active profile or reveal state changes
- **THEN** the viewer discards the prior lineup and playback
