# library-watch-history Specification

## Purpose

Let an owner keep watch history for some Libraries and turn it off for others, such as home recordings, without losing history already recorded.

## Requirements

### Requirement: Each Library has a watch history setting

Every Library SHALL carry a persisted `watchHistory` setting. It SHALL be on by default, including
for every Library that existed before the setting was introduced. The admin `libraries` query SHALL
return `watchHistory` for each Library.

#### Scenario: Existing Library after upgrade

- **WHEN** a server with existing Libraries applies the migration
- **THEN** every existing Library has `watchHistory` true

### Requirement: A manager can turn watch history off for a Library

The admin mutation `setLibraryWatchHistory(libraryID, enabled)` SHALL persist the setting and return
the Library's `LibraryInfo`. It SHALL require an Admin Session, SHALL reject an unknown Library and
SHALL write a `library.watch_history` activity record for the Library.

#### Scenario: Viewer cannot change the setting

- **WHEN** a non-admin session calls `setLibraryWatchHistory`
- **THEN** the call is refused and the setting is unchanged

#### Scenario: Manager turns history off

- **WHEN** an Admin Session calls `setLibraryWatchHistory` with `enabled: false`
- **THEN** the returned `LibraryInfo.watchHistory` is false and an activity record is written

### Requirement: Plays in a Library with history off are not recorded

While a Library's `watchHistory` is false, a playback report for its Media SHALL be accepted and
SHALL NOT write a history entry, resume position, watched mark, play count or last-played time, and
SHALL NOT scrobble. This SHALL apply to online reports, replayed offline events and plays credited
through a Player. Existing records SHALL be kept unchanged. Active playback SHALL still appear in
Live sessions.

#### Scenario: Online play

- **WHEN** a Profile plays Media to the end in a Library with history off
- **THEN** the report succeeds and the Profile's play history, progress and statistics are unchanged

#### Scenario: Offline play replayed later

- **WHEN** a client replays an offline event for Media in a Library with history off
- **THEN** the event gets a terminal status, so the client drops it, and nothing is recorded,
  including the replay ledger row

#### Scenario: Another Library is unaffected

- **WHEN** one Library has history off and a Profile plays Media in another
- **THEN** that play is recorded as before

#### Scenario: History turned back on

- **WHEN** a manager turns history on again
- **THEN** later plays are recorded, earlier records are still present and unrecorded plays do not
  appear

### Requirement: Deliberate actions still work with history off

Marking an item watched or unwatched, rating it and adding it to favorites or the watchlist SHALL
work in a Library with history off, as SHALL a history import a manager starts.

#### Scenario: Marking watched by hand

- **WHEN** a Profile marks an item watched in a Library with history off
- **THEN** the item is shown as watched
