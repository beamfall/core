# Put ambient slideshows on the group sync clock

Ticket: CORE-2989 (`queue:core:main`, PHOTOS-AMBIENT-GROUP-SYNC-1).

## Why

The Ambient Group Conductor keeps playback members aligned with a server-clock `present_at`
and a per-member clock offset, but it only knows media positions. A photo slideshow on two
rooms' screens has no shared timeline: each device advances on its own timer, so slides drift
apart within minutes and a late joiner starts at the first slide.

## What Changes

- `transitionGroup` accepts an optional slide timeline (`slideIndex`, `intervalMS`, `fadeMS`,
  `paused`, `queue`) next to its existing arguments. With `slideIndex` present the conductor
  anchors slide `slideIndex` one pre-buffer window ahead on the server clock; slide `k` after
  the anchor presents at `anchor + k × interval`, so members derive every change from the server
  clock and their calibrated offset instead of a local timer.
- The `group.sync` SSE payload gains `slides`, `slideIndex`, `intervalMS`, `fadeMS` and `queue`.
  `queue` is an opaque, client-owned sequence descriptor (for example the web slideshow path).
- `joinGroup` re-sends the current slide anchor, normalized to the join time, so a member that
  joins or reconnects mid-show syncs in on the current slide.
- An invalid timeline (negative index, interval outside 1 s–1 h, fade not below the interval,
  queue over 512 bytes, empty item) is refused with `invalid slide timeline`.

- `controlSession` gains `join-group` and `leave-group`, carrying `groupID`. The target is a live
  device session in the caller's own Profile, needs no active playback, and the group must exist.
  The event carries the group and no Media anchor; the target joins or leaves with its own
  calibration. `/v1` playback control refuses both (its body has no `groupID`).

No new mutation and no change to any result shape: the wire contract is unchanged.

## Out of scope

- The T7 remote buttons and the relay frame (CORE-2990).
- Client followers (tvOS, web): they consume the payload in their own repos.
