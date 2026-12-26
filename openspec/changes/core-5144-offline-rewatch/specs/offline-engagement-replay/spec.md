## MODIFIED Requirements

### Requirement: Offline position and completion merge rules

The server SHALL apply offline positions only at or after the stored event time, clamping future times to
its clock. Offline completion SHALL mark Media watched regardless of age. An unfinished offline rewatch
SHALL follow the same position rule and retain watched status and play count. A new position on watched
Media SHALL clear its import provenance. Each offline finish SHALL count once unless already held for
the Profile and Media.

#### Scenario: A finish the server already holds

- **WHEN** an offline finish matches any of the following for that Profile and Media
  - a manual watched mark at or after the played-at time
  - a counted online finish at or after that time from the same Device or missing a Device or event time
  - another online or offline finish played at the same instant
  - a finish from the same Device within a quarter of the Media's duration, using Device times
- **THEN** the server SHALL leave the state unchanged even if the Media has since been marked unwatched

#### Scenario: Dating an online finish

- **WHEN** the server compares a replay with an online finish
- **THEN** it SHALL use the report's event time capped at arrival, or arrival if the report has no time
- **AND** neither imported history nor an online report that added no play SHALL suppress the replay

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

- **WHEN** a completed offline event is replayed for Media the same Device finished online, or that was
  marked watched by hand, at or after its played-at time
- **THEN** the play count is unchanged

#### Scenario: An online finish that arrived late

- **WHEN** a completed offline event is replayed for Media finished online before its played-at time,
  and the online report arrived after it
- **THEN** the play count rises by one

#### Scenario: A later online finish on another Device

- **WHEN** a completed offline event is replayed for Media another Device finished online later
- **THEN** the play count rises by one

#### Scenario: Watched threshold online, end offline

- **WHEN** a Device reports Media past its watched threshold online and replays the end of that play
  from offline moments later
- **THEN** both are one play

#### Scenario: Partial play of watched Media

- **WHEN** a partial offline event newer than the stored position is replayed for Media already
  watched
- **THEN** the Media stays watched, its play count is unchanged and the event's position becomes its
  resume position

#### Scenario: Rewatch of imported history

- **WHEN** an offline event newer than the stored position is replayed for Media whose watch history
  was imported
- **THEN** the stored position no longer carries the import's provenance
