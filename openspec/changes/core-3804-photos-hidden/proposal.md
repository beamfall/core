# Per-Profile Hidden photos inside a shared Library

Ticket: CORE-3804 (`queue:core:main`), PHOTOS-HIDDEN-1.

## Why

A household shares one photo Library, but a person needs to keep some photos to themselves
without moving them to another Library. Private albums exist since CORE-2992; an individual
photo still shows in every other Profile's grid, search, places, albums and Home rails.

## Design choice

A Hidden photo is a per-Profile flag on the Media item, and Reveal (the existing unlock) is the
key that shows it again. Core stays domain-agnostic: the flag is on any Media, the clients call
it Hidden.

- `media_hidden(media_id, profile_id, hidden_at_ms)` in both catalog planes (catalog migration
  0162, encrypted-library migration 0027). One owner per Media item; no Profile foreign key, so
  a removed Profile's Hidden items stay hidden.
- The rule lives in the shared visibility predicate every Media read composes
  (`mediaVisibilitySQL` / `planeMediaVisibilitySQL`, wrapping the certification clause), so
  lists, search, facets, entity counts, Collections and covers, Home rails, the media read and
  the artwork and byte routes all apply it with no per-path code:
  - the owner's revealed session sees the item;
  - a server-internal full scan (revealed, all Libraries, no viewer) sees it;
  - everyone else does not: other Profiles revealed or not, the owner while locked, the ops
    token, admin keys and plugin grants.
- `setMediaHidden(mediaID, hidden)` is owner-revealed only; any other caller gets "unknown
  media", the answer a missing id gets. `MediaInfo.hidden` reports the flag to that session.
- A `hidden` Source kind lists the caller's Hidden items, newest first, revealed only. It needs
  no wire change: unknown kinds already return an empty list.
- Private albums are CORE-2992 private Collections, unchanged.

## Wire

Adds `setMediaHidden` and the optional `MediaInfo.hidden`. Goldens are regenerated; no wire
version is published in this change.
