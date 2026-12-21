## ADDED Requirements

### Requirement: Share destinations without credentials
The Viewer SHALL share a single playback or Library destination through a configured public HTTPS endpoint, preferring a connected relay. Sharing SHALL NOT convey authorization, session data or signed stream URLs.

#### Scenario: Sharing at home
- **WHEN** a local viewer shares a title with a connected relay
- **THEN** the link names that HTTPS server, Media identifier and playback second
- **AND** recipients remain subject to the server's device, Profile and playback policy

#### Scenario: No external path
- **WHEN** no usable public endpoint is advertised
- **THEN** the viewer explains that remote sharing is unavailable without copying an internal address

### Requirement: Resume a shared destination after pairing
A browser SHALL preserve a validated same-server playback or Library path through enrollment and offer a user-initiated native handoff for playback links.

#### Scenario: First visit
- **WHEN** a new device opens the link
- **THEN** it must follow the server's normal enrollment policy before browser playback or browsing
- **AND** arbitrary redirects and credential-bearing destinations are rejected

#### Scenario: Cast from the relay
- **WHEN** an approved viewer casts from the relay HTTPS page
- **THEN** the receiver uses the server-issued playback and caption URLs at that origin without the viewer's session credentials
