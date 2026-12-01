# Ambient remote and relay frame

Ticket: CORE-2990 (`queue:core:main`, PHOTOS-REMOTE-RELAY-1). Builds on CORE-2989.

## Why

CORE-2989 put ambient slideshows on the group sync clock, but only a member could move the
timeline, and the group did not know which item a slide showed. The photos design's T7 remote
(a phone or the web app) needs skip, pause, favourite, hide-from-ambient and "open on my phone",
and a household TV reached through the relay needs the same frames without port forwarding.

## What Changes

- `transitionGroup` accepts `slideAction` (`next`, `previous`, `pause`, `resume`, `hide`,
  `current`) and an optional `item`. Any session of the group's Profile may send it without
  joining: skips present one pre-buffer window ahead, pause holds the showing slide, resume
  restarts its interval now, and `current` reads the showing slide without broadcasting.
- A starting member may pass `slideItems` (at most 1000 media IDs) so the group names the item
  each slide shows; the loop wraps.
- `hide` drops an item (default: the showing one) from the sequence for the life of the group.
  The `group.sync` payload gains `hidden`; members drop those items before counting indexes.
- The web app gains `/ambient-remote`: the showing slide's art, pause/resume as the primary
  action, skip, favourite (existing `setFavorite`), hide, and open in the viewer on this device.
- beamfall-relay's real-binary E2E gains a leg that runs the slideshow and remote through the
  relay and reads the frames from the relayed event stream.

No new GraphQL field and no result-shape change: the wire contract is unchanged.

## Out of scope

- Durable per-Profile hide-from-ambient across groups (needs a store migration).
- A group list for the remote; it attaches on the next slide frame it hears.
- Sharing an album to another household's Profile (PHOTOS-HOUSEHOLD-SHARE-1).
