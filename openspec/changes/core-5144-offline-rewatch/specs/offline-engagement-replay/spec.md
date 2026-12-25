## MODIFIED Requirements

### Requirement: Offline position and completion merge rules

The server SHALL apply an offline position only when its played-at time is at or after the stored
playback event time, clamping a future played-at time to the server clock; SHALL mark Media watched
for a completed event whatever its timestamp; and SHALL never un-complete watched Media from an
offline event. Each offline finish SHALL count one play. A finish of Media already watched SHALL
NOT count when a finish reported online or a manual watched mark exists at or after its played-at
time, or when another offline finish was played at the same instant. An unfinished offline play of
watched Media SHALL set the resume position under the same latest-time rule and SHALL leave the
Media watched and its play count unchanged.

#### Scenario: An older offline position

- **WHEN** an offline event's played-at time is older than the position recorded online
- **THEN** the online position is kept

#### Scenario: Offline completion

- **WHEN** a completed offline event is replayed for unwatched Media, even with an older timestamp
- **THEN** the Media is watched, its resume point is cleared and its play count rises by one

#### Scenario: Two offline finishes

- **WHEN** a client replays two completed events for one Media, with or without a partial event
  between them
- **THEN** the play count rises by two, and replaying the same batch again changes nothing

#### Scenario: A finish the server already has

- **WHEN** a completed offline event is replayed for Media finished online or marked watched by hand
  at or after its played-at time
- **THEN** the play count is unchanged

#### Scenario: Partial play of watched Media

- **WHEN** a partial offline event newer than the stored position is replayed for Media already
  watched
- **THEN** the Media stays watched, its play count is unchanged and the event's position becomes its
  resume position
