## MODIFIED Requirements

### Requirement: Closed session-control vocabulary with typed arguments

The server SHALL accept exactly the session-control verbs `pause`, `resume`, `stop`, `skip-media`,
`skip-track`, `seek`, `set-volume`, `mute`, `unmute`, `select-audio-track`,
`select-subtitle-track`, `play-media`, `display-message`, `join-group` and `leave-group`. Each verb SHALL take only its own
arguments, and the server SHALL reject a missing, malformed, out-of-range or misplaced argument as a
client error without writing an outbox event.

#### Scenario: Seek carries a position

- **WHEN** a same-Profile device sends `seek` with `positionMs` 90000 to a session with an active
  playback
- **THEN** a `session.control` event addressed to that session carries `command` `seek` and
  `positionMs` 90000

#### Scenario: Skip defaults to next

- **WHEN** a device sends `skip-track` with no direction
- **THEN** the event carries `direction` `next`

#### Scenario: Subtitle track off

- **WHEN** a device sends `select-subtitle-track` with no track
- **THEN** the event carries an empty `trackID`, meaning subtitles off

#### Scenario: Misplaced argument

- **WHEN** a device sends `pause` with a `positionMs`
- **THEN** the request fails with "pause does not take that argument" and no event is written

#### Scenario: Volume out of range

- **WHEN** a device sends `set-volume` with volume 101
- **THEN** the request fails and no event is written

#### Scenario: Message with control characters

- **WHEN** a device sends `display-message` with text containing a control character, blank text or
  more than 256 characters
- **THEN** the request fails and no event is written

#### Scenario: Group membership carries a group

- **WHEN** a device sends `join-group` or `leave-group` with no `groupID`
- **THEN** the server rejects it as a client error and writes no outbox event
