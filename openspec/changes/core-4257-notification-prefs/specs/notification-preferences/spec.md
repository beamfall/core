## ADDED Requirements

### Requirement: Profile notification preference matrix

The server SHALL keep, per Profile, an inbox and a push choice for every notification kind in the
closed vocabulary. A kind with no stored choice SHALL behave as inbox on and push on. Only the
calling Profile SHALL read or change its own choices.

#### Scenario: Defaults preserve current behaviour

- **WHEN** a Profile has never saved a preference
- **THEN** every kind is created in its inbox and pushed exactly as before

#### Scenario: Another Profile cannot read or change the matrix

- **WHEN** a session reads or sets notification preferences
- **THEN** the server acts on the session's own Profile only, and an unknown kind is refused

### Requirement: Creation and dispatch honour the matrix

The server SHALL NOT create an inbox notification of a kind the recipient turned off for the inbox,
and SHALL NOT push a notification of a kind the recipient turned off for push. Push SHALL require
the inbox, since a push carries only the inbox notification ID.

#### Scenario: Push turned off

- **WHEN** an adult turned push off for access requests and a child asks for access
- **THEN** the adult's inbox gets the request and no push is sent

#### Scenario: Inbox turned off

- **WHEN** a Profile turned the inbox off for Watch Party invites
- **THEN** no invite notification is written for that Profile and none is pushed

### Requirement: Watchlist arrival notifications

When new ordered Media lands under a container Entity on a Profile's watchlist, the server SHALL
notify that Profile once per container per pass, counting the new Media and referencing the newest.

#### Scenario: Episode lands under a watchlisted container

- **WHEN** a Profile watchlisted a container and a new ordered child Media is inserted
- **THEN** that Profile gets one watchlist-arrival notification with the Media count

### Requirement: Watchlist arrivals are deduplicated across restarts

The server SHALL advance a durable cursor in the same transaction that writes watchlist-arrival
notifications, so an arrival is never notified twice.

#### Scenario: Restart does not repeat

- **WHEN** the server restarts after a pass recorded an arrival
- **THEN** the next pass does not notify that arrival again

### Requirement: Watchlist arrivals are reveal-filtered

The server SHALL skip disabled Profiles, Libraries the Profile cannot see without revealing, and
Media above its certification ceiling. The inbox read SHALL hide the notification when its newest
Media is trashed, gone or no longer visible to the reader.

#### Scenario: Hidden content stays hidden

- **WHEN** the new Media is in a restricted Library or above the Profile's ceiling
- **THEN** no notification is created for that Profile
