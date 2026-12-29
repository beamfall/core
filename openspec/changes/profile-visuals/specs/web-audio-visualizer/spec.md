## ADDED Requirements

### Requirement: Portable visualization settings
The player SHALL read and save visualization settings per profile, allow a local override scoped to that profile and device, and apply only supported effects and bounded parameters.

#### Scenario: Shared rotation
- **WHEN** the listener saves a rotation and effect tuning on one client
- **THEN** another compatible client opening the same profile uses that rotation and tuning while respecting motion and artwork constraints

#### Scenario: Device override
- **WHEN** a listener changes settings while the device override is active
- **THEN** the change stays on that device and returning to shared settings restores the profile values
