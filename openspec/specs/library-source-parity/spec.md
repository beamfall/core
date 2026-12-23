# library-source-parity Specification

## Purpose

Every covered plugin uses one implementation for local and shared libraries, and each server keeps control of its own catalog, playback and access while personal state stays with the viewing profile.

## Requirements

### Requirement: One implementation for each covered mergeable plugin
The viewer SHALL use a single implementation of each covered plugin's presentation and actions for local, linked and merged libraries. Initial coverage is Music, Film/TV and Audiobooks. Adding coverage SHALL require conformance tests for all three modes.
#### Scenario: Change library source
- **WHEN** the same plugin and equivalent permissions are available through any of the three modes
- **THEN** the viewer offers the same applicable layout, grouping, details, browsing, queue and personal actions
- **AND** only capabilities, availability, authorization and copy selection can limit behavior

### Requirement: Owner scoped catalog and playback
The viewer SHALL keep owner, library and file identity through queries, detail reads, queue transitions and playback. Each owner SHALL recheck grants.
#### Scenario: Play a queue across sources
- **WHEN** a viewer starts or shuffles a list, inserts or appends an item, or advances between servers
- **THEN** the selected playable copy is resolved at playback time and the queue survives page navigation
- **AND** unavailable or browse-only copies cannot play and an unrelated copy never substitutes for a selected file
#### Scenario: Multiple versions
- **WHEN** several playable files represent one work
- **THEN** one detail offers the available choices and a single playable version needs no choice

### Requirement: Personal state follows the viewing profile
Personal actions SHALL remain scoped to the viewing profile and verified content identity. Private data SHALL NOT be sent to another owner.
#### Scenario: Return to an authorized copy
- **WHEN** a viewer returns to the same content via another library
- **THEN** favourites, playlists, ratings, hidden state and progress follow confirmed matches without merging ambiguous editions
- **AND** profile or reveal changes clear stale views and queue access

### Requirement: Plugin behavior across sources
The viewer SHALL preserve the plugin's ordering, grouping and playback policy for all three modes.
#### Scenario: Browse and play
- **WHEN** a viewer browses Music, Film/TV or Audiobooks
- **THEN** music supports ordered tracks and radio, video supports related titles and versions, and books retain ordered parts and resume positions

### Requirement: Explicit production bridge
The production web viewer SHALL enable linked and merged libraries only with an explicit opt-in and valid public peer configuration. An optional loopback guest SHALL forward only authorized requests to configured owners over mutual TLS. The browser SHALL receive no guest keys or owner session cookies.

#### Scenario: Default installation
- **WHEN** no bridge is configured or public configuration is invalid
- **THEN** the viewer uses the local library without peer requests

#### Scenario: Configured installation
- **WHEN** a configured user opens a linked or merged library
- **THEN** the same viewer runs through the guest with profile checks and the approved owner permissions

#### Scenario: Unauthorized request
- **WHEN** a caller presents an incorrect origin or inactive profile
- **THEN** the guest rejects the request before contacting the owner
