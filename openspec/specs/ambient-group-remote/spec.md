# ambient-group-remote Specification

## Purpose

Let another session of the same Profile control the slides displayed by an Ambient Group, including over a relay connection.

## Requirements

### Requirement: Ambient remote drives the slide timeline

Any session of an Ambient Group's Profile SHALL be able to drive the group's slide timeline
through `transitionGroup` with `slideAction` (`next`, `previous`, `pause`, `resume`, `hide`,
`current`) without joining the group. `current` SHALL return the showing slide without
broadcasting; every other action SHALL broadcast the new timeline on `group.sync`. A session of
another Profile SHALL be refused, and an unknown action SHALL fail with `invalid slide command`.

#### Scenario: Pause holds and resume restarts the interval

- **WHEN** the remote sends `pause`, an hour passes, and it sends `resume`
- **THEN** the same slide stays on screen while paused, and on resume it presents now with the next slide one interval later

#### Scenario: The remote skips without joining

- **WHEN** a session of the group's Profile that is not a member sends `slideAction` `next`
- **THEN** the outbox carries a `group.sync` slide transition for the following index, presenting one pre-buffer window from now

#### Scenario: A group with no slides refuses a remote command

- **WHEN** the remote sends `slideAction` `next` to a group showing no slides
- **THEN** the call fails with `the group shows no slides` and nothing is broadcast

### Requirement: Hide from Ambient

`slideAction` `hide` SHALL add the given item, or the showing item when none is given, to the
group's hidden set, and every later slide transition SHALL carry the set as `hidden`. Members
SHALL drop hidden items before counting slide indexes. Hiding the showing item SHALL bring the
next item in at the same index one pre-buffer window from now; hiding another item SHALL keep
the showing item on screen. The set SHALL survive a member restarting the slideshow.

#### Scenario: Hiding the showing slide

- **WHEN** the sequence is m0, m1, m2, m1 is showing, and the remote sends `hide`
- **THEN** the broadcast names slide index 1 showing m2 and `hidden` is [m1]

### Requirement: Slide items let the remote name the showing item

A member starting a slideshow MAY pass `slideItems`, at most 1000 non-empty media IDs. The group
SHALL then name the item each slide shows, wrapping past the end, in every transition and in
`current`. A longer list or an empty ID SHALL be refused.

#### Scenario: Current names the showing item

- **WHEN** a slideshow started with `slideItems` [m0, m1, m2] has advanced to slide 1
- **THEN** `slideAction` `current` returns item m1 and broadcasts nothing

### Requirement: Ambient frame over the relay

A household TV reached only through the relay SHALL receive slide transitions on its relayed
event stream, and a remote reached through the relay SHALL drive them, with no port forwarding.

#### Scenario: Relay E2E slideshow

- **WHEN** a TV forms and joins a group through the relay, starts a slideshow and a remote sends `next` through the relay
- **THEN** the relayed event stream carries both slide transitions
