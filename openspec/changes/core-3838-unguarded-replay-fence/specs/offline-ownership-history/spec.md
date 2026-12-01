## ADDED Requirements

### Requirement: An unguarded report from before an erasure is ignored

Core SHALL ignore a report that names no history token when its client event time is at or
before the purge of its Media, a purge that could not name its Media, or the owner's newest
history deletion. It SHALL record nothing for such a report and SHALL answer so that the client
does not send it again. A report with a later event time, or with none, SHALL be unaffected.

#### Scenario: An offline replay played before a purge is ignored after a re-import

- **WHEN** a Media is purged, the same content is imported again, and `replayOfflineEngagement`
  carries a play of that Media whose played-at time is before the purge
- **THEN** the event is answered `rejected`, no history and no ledger row is written, and a
  resend is answered the same way

#### Scenario: A backdated playback report before a purge is ignored

- **WHEN** a Media is purged, the same content is imported again, and `reportPlayback` carries an
  event time at or before the purge and no expected history token
- **THEN** the report is answered as a success and writes no history

#### Scenario: A report from before a history deletion is ignored

- **WHEN** an owner deletes history and an unguarded report for a Profile of that owner carries
  an event time before the deletion
- **THEN** the report writes no history, and an unguarded report of another owner is unaffected

#### Scenario: A report made after the erasure is recorded

- **WHEN** an unguarded report for the re-imported Media carries an event time after the purge
- **THEN** the report is applied

### Requirement: Purge fences outlive the offline replay window

Core SHALL keep the purge fence of a Media for at least the unguarded replay window of 180 days,
whether or not any owner holds a history token. Past the window core MAY replace fences that no
live token can still match with a single all-Media fence carrying the newest of their times, and
SHALL then ignore every unguarded report at or before that time. The purge records SHALL stay
bounded.

#### Scenario: A fence is kept inside the window

- **WHEN** a Media is purged and every live token is issued after that purge
- **THEN** an unguarded report for that Media from before the purge is still ignored, and one
  for another Media is applied

#### Scenario: A folded fence never admits what it ignored

- **WHEN** a later purge runs after the window has passed for an earlier fence
- **THEN** the earlier fence is folded into the all-Media fence, and an unguarded report from
  before the earlier purge is ignored for any Media
