## MODIFIED Requirements

### Requirement: Offline position and completion merge rules

The server SHALL apply an offline position only when its played-at time is at or after the stored
playback event time, clamping a future played-at time to the server clock; SHALL mark Media watched
for a completed event whatever its timestamp; and SHALL never un-complete watched Media from an
offline event. Each offline finish SHALL count one play, except one the server already has. The server
SHALL treat an offline finish as already held when any of these exists for the Profile and Media:

- a manual watched mark, or an online finish whose report names no Device or no event time, at or after
  the played-at time;
- an online finish by the same Device at or after the played-at time;
- another finish, online or offline, played at the same instant;
- a finish by the same Device within a quarter of the Media's duration of the played-at time, which is
  one play that passed the watched threshold and then reached the end.

The server SHALL date an online finish by the event time its report carries, no later than the report's
arrival, and by its arrival when it carries none. Imported history SHALL NOT make a finish already held.
A finish already held SHALL change nothing, even when the Media is unwatched again since. An unfinished offline play of watched Media SHALL set the resume position
under the same latest-time rule and SHALL leave the Media watched and its play count unchanged. An
offline play of watched Media that sets the resume position SHALL clear the import provenance of the
position it replaces.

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
