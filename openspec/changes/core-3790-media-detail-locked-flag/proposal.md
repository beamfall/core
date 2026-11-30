# Media detail locked flag and own access-request read

Ticket: CORE-3790 (`queue:core:main`). Follows CORE-2111.

## Why

The `media(id)` detail read had no Locked state, so a direct link to a Locked item showed Play
instead of "Ask a parent", and a managed Profile could not read its own resolved request, so a
denial vanished on a fresh load.

## What Changes

- `MediaInfo` gains additive optional `locked` and `accessRequest`. `locked` reuses the browse
  cards' Locked rule; a Locked read withholds credits and attribution, as a card carries none.
- `accessRequest` is the caller's own latest request for the item (pending, granted, denied,
  suppressed), returned for a managed Profile only and never another Profile's.
- Web: AccessRequestControl starts from that read, refetches on focus and an interval while
  pending, and drops the gate once answered. A Locked item hides every action for a managed
  Profile, not only Play. The `access-request` notification is labelled and links to Console
  Profiles access.
- Wire contract: additive MediaInfo fields; a new versioned artifact (minor) and registry pin
  are the owner's step and are not part of this change.

## Impact

`internal/graph`, `internal/store`, wire goldens, web media detail, notifications, Console access.
