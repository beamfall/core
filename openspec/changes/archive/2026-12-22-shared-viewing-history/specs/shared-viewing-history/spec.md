## ADDED Requirements
### Requirement: Consistent details and resume
The Viewer SHALL preserve a single Profile's detail and watch position for an authorized local content match across playback sources.
#### Scenario: Change source
- **WHEN** a Profile pauses an authorized matching copy and chooses another source
- **THEN** the same detail and resume point are available
#### Scenario: No matching authorized copy
- **WHEN** content has no compatible visible local match
- **THEN** only the selected owner's metadata and playback history are used
#### Scenario: Permission loss
- **WHEN** a peer playback lease is revoked or has browse-only access
- **THEN** the owner rejects progress writes

### Requirement: Compare server media before playback
The Viewer SHALL place each server's reported stream facts beside its own playback control without starting a stream.
#### Scenario: Different copies
- **WHEN** a viewer opens a shared video with multiple sources
- **THEN** each source shows its own reported resolution, dynamic range, video codec and audio format where known
- **AND** missing facts are never inferred from another source

### Requirement: Offer merge choices across compatible libraries
The Viewer SHALL offer same-plugin libraries across available servers for explicit merging without a domain-specific list.
#### Scenario: Matching libraries exist
- **WHEN** a Profile opens the merge editor
- **THEN** equally named compatible libraries on different servers automatically appear in Merged Libraries, with no writes to source libraries or saved Profile preferences
- **AND** compatible libraries with custom names remain manually selectable and saved groups take precedence over automatic matches
#### Scenario: Ordered or audio content
- **WHEN** authorized matching items include container, sequence, or audio format facts
- **THEN** preserve that context, offer the appropriate stream indicators, and honor the plugin's resume policy
#### Scenario: Customize an automatic group
- **WHEN** the Profile chooses a generated group in the editor
- **THEN** it starts with the current name and members and persists only on Save
- **AND** restoring automatic grouping removes the override and leaves all source libraries intact
