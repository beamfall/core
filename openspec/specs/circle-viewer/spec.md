# circle-viewer Specification

## Purpose

Circles lets a Viewer browse and play media from multiple servers in one client while each server controls which libraries it shares and how playback is delivered.

## Requirements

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

### Requirement: Owner controls per-peer distribution
The owner SHALL choose private, browse-only, direct playback or direct playback with optional fallback independently per library and peer. Unconfigured libraries SHALL be private.
#### Scenario: Owner reachable
- **WHEN** the client can fetch a signed media range directly
- **THEN** playback uses the owner's endpoint without guest media forwarding
#### Scenario: Policy denial
- **WHEN** the owner refuses a direct request
- **THEN** the client does not retry through the guest
#### Scenario: Transport failure
- **WHEN** the owner cannot be reached directly
- **THEN** the client may relay only if the owner explicitly offered fallback

### Requirement: Shared libraries in normal navigation
The Viewer SHALL expose authorized peer libraries in the sidebar and include their keyword results in both header and full search. A Profile MAY bind compatible library instances into a named view without changing any source library.
#### Scenario: Three sources with different catalogs
- **WHEN** three libraries with the same plugin are selected for a named view
- **THEN** the view shows their union, offers each source for matching content IDs, and keeps unrelated libraries separate
#### Scenario: One peer unavailable
- **WHEN** a member cannot be fetched
- **THEN** the other members remain usable and unavailable sources are identified

### Requirement: Profile-scoped bindings
Circles clients SHALL store merged views through Core clientPrefs on the browsing Profile. Each group uses circles.library.v1.<group-id> with a JSON object containing name, pluginID and members (serverID and libraryID). The local server uses "local". Remote IDs are stable peer identifiers configured for the browsing server, independent of client-specific display names or routes. A binding grants no access.
#### Scenario: First upgrade
- **WHEN** a Profile has no initialized binding set
- **THEN** the client imports valid existing browser groups once, retains the source on failure and writes circles.library.v1.initialized last
#### Scenario: Multiple clients
- **WHEN** one client saves or removes a group
- **THEN** another client reading that Profile sees the change without copying local storage, including when no groups remain
#### Scenario: Profile switch
- **WHEN** the active Profile changes during a read
- **THEN** the new Profile never receives the previous Profile's results or queued writes
