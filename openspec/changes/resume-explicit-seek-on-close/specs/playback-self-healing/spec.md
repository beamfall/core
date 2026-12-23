## MODIFIED Requirements
### Requirement: The web player reports only presented progress

The web player SHALL report the last presented position during a pending seek or before the next frame is decoded. Before initial presentation it SHALL report nothing. When closing after playback has begun, it SHALL preserve the latest explicit viewer seek as a paused resume position even if decoding is pending, without treating that intent as completion. This exception applies to local, linked and merged libraries and SHALL exclude automatic seeks, failed loads and retired profiles.

#### Scenario: A far seek stalls
- **WHEN** the viewer pauses while a pending seek has not produced a frame
- **THEN** ordinary progress remains at the last presented position

#### Scenario: Close immediately after a viewer seek
- **WHEN** a viewer commits a seek in the full or compact player and closes before the seek settles
- **THEN** the resumable item reopens at the requested position for that profile

#### Scenario: Automatic recovery seek
- **WHEN** the player closes during an automatic recovery seek
- **THEN** the automatic target does not replace the last presented position
