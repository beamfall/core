## ADDED Requirements

### Requirement: Live read feature follows the wired composition

Core SHALL list `live-read-v1` in `/health.features` only when the running composition has at
least one live-source provider, the live tuner wired into playback, the live HLS route wired, and
FFmpeg resolving on PATH at the time of the response. Core SHALL NOT derive the feature from a
plugin ID.

#### Scenario: Live surface wired

- **WHEN** the server composes a live-source provider, the live tuner and the live HLS route, and
  FFmpeg resolves
- **THEN** `/health.features` includes `live-read-v1`

#### Scenario: No live provider

- **WHEN** the server has no live-source provider, as in an App Store build
- **THEN** `/health.features` omits `live-read-v1`

#### Scenario: Partial composition

- **WHEN** the live surface is marked wired but the live HLS route has no handler, or FFmpeg does
  not resolve
- **THEN** `/health.features` omits `live-read-v1`

### Requirement: Provider-neutral visible live Library projection

Core SHALL expose an authenticated `liveLibraries` Graph read whose entries carry only a Library ID
and title, never a plugin or provider identity, locator, origin, credential or setup detail. When
the live surface is not wired, the read SHALL return an empty list. The `libraries` read and the
manifest SHALL keep carrying `pluginID` unchanged.

#### Scenario: Visible live Library

- **WHEN** an authenticated viewer can see a live Library with a served provider and a visible Live
  Source
- **THEN** `liveLibraries` lists the Library's ID and title and nothing that names its provider

#### Scenario: Live surface not wired

- **WHEN** the server did not wire the live surface
- **THEN** `liveLibraries` returns an empty list

#### Scenario: Unauthenticated read

- **WHEN** a request without a session reads `liveLibraries`
- **THEN** Core refuses it as it refuses any session read

### Requirement: Live Library projection lists only usable Libraries

Core SHALL list a Library in `liveLibraries` only when the session's Library filter shows it, it is
bound to an active, unsuppressed live-source bundle with a provider in the tune path, and its lineup
has at least one Live Source the session's certification ceiling does not hide.

#### Scenario: Hidden Library

- **WHEN** the Library is restricted and the session is not revealed, is outside the Profile's
  grants, or is sealed
- **THEN** `liveLibraries` does not list it

#### Scenario: Certification hides every source

- **WHEN** the session's certification ceiling hides every Live Source in the Library
- **THEN** `liveLibraries` does not list it

#### Scenario: Provider not served

- **WHEN** the bound plugin is suppressed, inactive, does not declare the live-source feature, or
  has no provider in the tune path
- **THEN** `liveLibraries` does not list the Library

### Requirement: Live Library projection honours store sensitivity

For an App Store-distribution session or build, Core SHALL leave out of `liveLibraries` any Library
whose bound plugin has a store sensitivity other than empty or `acquisition-adjacent`, or that
is not an official signed bundle with first-party, trusted standing.

#### Scenario: Store-sensitive provider in a store session

- **WHEN** an App Store-distribution session reads `liveLibraries` and the Library's provider has a
  store sensitivity other than `acquisition-adjacent`
- **THEN** `liveLibraries` does not list it

#### Scenario: Third-party provider in a store session

- **WHEN** an App Store-distribution session reads `liveLibraries` and the Library's provider is a
  third-party or sideloaded live-source bundle
- **THEN** `liveLibraries` does not list it
