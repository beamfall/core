# Share private albums with household Profiles and Ambient screens

Ticket: CORE-2988 (`queue:core:main`), PHOTOS-HOUSEHOLD-SHARE-1. Builds on CORE-2992
(`core-2992-private-collections`), which made a Collection private to its owner Profile and
named sharing a non-goal.

## Why

A private album is only useful to the household if its owner can show it to someone: a partner
on their own Profile, or the living-room display running Ambient. Today a private Collection is
visible to its owner alone, and the only alternative is making it household-wide from a manager
Device, which gives every Profile edit-by-manager access.

## Design choice

- A read-only share set per private Collection, in a new `collection_share` table in both
  catalog planes (catalog migration 0159, encrypted-library migration 0025, append-only).
  A row is either a Profile grant (`grantee_kind = 'profile'`) or the single Ambient grant
  (`grantee_kind = 'ambient'`). Rows cascade with the Collection and travel with a Library on
  Encrypted Library evacuation.
- Ambient Groups are in-memory and carry no durable id, so the durable Ambient share means
  "shared screens may show it": a player-bound scope or an `ambientQueue` read. `LibraryFilter`
  gains `SharedScreen`; a shared screen sees a private Collection only through the Ambient
  grant, even when it runs as the owner Profile.
- Visibility is decided per request from the share rows, so a grant or a revoke applies to the
  next read with no cache to invalidate. A share never widens Library access, Reveal or Sealed
  visibility: members stay filtered by the viewer's own filter.
- Shares grant reads only. Every edit (rename, trash, members, order, cover, shares) stays with
  the owner Profile; a grantee gets `collection is shared read-only` (FORBIDDEN). Any other
  Profile still gets `unknown collection`, exactly as for an id that does not exist. A grantee
  never sees the owner's trash.
- GraphQL: `collectionShares(id)` (owner only) and `setCollectionShares(id, profileIDs,
  ambient)`, which replaces the set. Grantees must be enabled, non-Player Profiles; a shared
  screen cannot manage shares. `Collection` gains `sharedWithMe` and `ownerProfileID`.
- Web: an owner-only Share sheet on the Collection page (Profile checkboxes, an Ambient
  switch, one Save), a "Shared with you" section on the Collections page naming the owner, and
  no edit controls on a shared album.

## Non-goals

- Shares on household Collections (already visible to every Profile).
- Cascading a share to child Collections; each Collection is shared on its own.
- Per-Ambient-Group targeting; that needs durable Ambient Group ids.
- Native clients (beamfall-apple, beamfall-android) "Shared with you" surfaces; they read the
  new fields after the next wire publish.

## Wire

Additive: two fields and two Collection properties. Goldens are regenerated locally; no wire
contract version is published by this change.
