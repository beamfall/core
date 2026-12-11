## ADDED Requirements

### Requirement: Slide timeline on the group sync clock

A group member SHALL be able to start or restate a slideshow timeline through `transitionGroup`
by passing `slideIndex` with an interval, an optional fade, a paused flag and an opaque queue
descriptor. The conductor SHALL anchor that slide one pre-buffer window after the server's
current time and broadcast it on the Profile-gated `group.sync` event with `slides` set. Slide
`k` after the anchor SHALL present at the anchor time plus `k` intervals; a paused timeline SHALL
hold its anchored slide.

#### Scenario: A slide transition broadcasts the anchored timeline

- **WHEN** a joined member calls `transitionGroup` with `slideIndex` 3, `intervalMS` 12000 and `fadeMS` 2000
- **THEN** the outbox carries one `group.sync` event with `slides` true, `slideIndex` 3, `intervalMS` 12000, `fadeMS` 2000, the queue descriptor, and `presentAtMS` equal to now plus the pre-buffer window

#### Scenario: An invalid timeline is refused

- **WHEN** a member calls `transitionGroup` with `intervalMS` below one second
- **THEN** the call fails with `invalid slide timeline` and nothing is broadcast

#### Scenario: A non-member cannot drive the slideshow

- **WHEN** a session that has not joined the group calls `transitionGroup` with a slide timeline
- **THEN** the call is refused and the timeline is unchanged

### Requirement: Joiners sync into a running slideshow

When a session joins or rejoins a group that has a slide timeline, the conductor SHALL re-send
the timeline normalized to the join time, so the joiner presents the current slide at the shared
schedule instead of restarting the show.

#### Scenario: A rejoining member receives the current anchor

- **WHEN** a member rejoins a group whose slideshow is running
- **THEN** a `group.sync` event with `slides` true and the current slide index is broadcast

### Requirement: Remote join and leave

A device SHALL be able to ask another live device session in its own Profile to join or leave an
existing ambient group with the `join-group` and `leave-group` verbs, which carry a `groupID`. The
target SHALL NOT need active playback, and the event SHALL carry the group and no Media anchor.

#### Scenario: A remote moves an idle screen into the group

- **WHEN** a same-Profile device sends `join-group` with an existing `groupID` to an idle device session
- **THEN** a `session.control` event addressed to that session carries `command` `join-group` and the `groupID`, with no `mediaID`

#### Scenario: An unknown group is refused

- **WHEN** a device sends `join-group` with a `groupID` that does not exist for its Profile
- **THEN** the call fails with `unknown group` and nothing is written

#### Scenario: Another Profile's session is unknown

- **WHEN** a device sends `join-group` to a session in another Profile
- **THEN** the call fails with `unknown session`

#### Scenario: The v1 surface refuses group verbs

- **WHEN** a key sends `join-group` or `leave-group` to `/v1` playback control
- **THEN** it answers 400, because the `/v1` body cannot carry a `groupID`
