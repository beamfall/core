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
