# Profile-private Collections (manual albums)

Ticket: CORE-2992 (`queue:core:main`), PHOTOS-MANUAL-ALBUMS-1.

## Why

The photos design (core-private `docs/design/photos.md` §5.2) asks for manual albums "as core
collections over Media": a Profile creates an album, adds and removes items, reorders them and
picks a cover. Today every Collection is household-shared and only a manager Device may edit
one, so a Profile cannot keep a private album, and a phone or TV with the viewer role cannot
create one at all.

## Design choice

Reuse the existing ordered static **Collection** (`collection` / `collection_media`, CORE-1684)
instead of a new album table. Core stays domain-agnostic: no "photo" or "album" identifier
enters the schema or the wire; the clients call a private Collection an album.

- Two nullable columns on `collection` in both catalog planes (catalog migration 0158,
  encrypted-library migration 0024): `owner_profile_id` and `cover_media_id`.
  `owner_profile_id` NULL is today's household Collection; a value makes the Collection
  private to that Profile.
- `store.LibraryFilter` gains `ViewerProfileID`, stamped by `auth.Scope.LibraryFilter()`.
  Every filtered Collection read (membership resolve, the `collection` Source kind, member
  mutations, Station seeds) hides a private Collection whose owner is not the viewer, with the
  same answer as an unknown id. A filter without a viewer (server-internal scans, plugin
  grants) never sees a private Collection: it fails closed.
- `Collections()` keeps returning household Collections only; `CollectionsForProfile()` adds
  the viewer's own private ones. Callers that do not name a viewer (migration import, Home
  pinnables) therefore never list a private Collection.
- The cover is a member Media id. Clients read it through the same visibility filter as
  members, so a cover the viewer cannot see is reported empty and a removed member clears it.

## What Changes

- GraphQL `Collection` gains `private` and `coverMediaID`. `createCollection(private: true)`
  makes a private Collection; `updateCollection(coverMediaID)` sets or clears the cover.
- The seven Collection mutations move from the static manager-device gate to an in-handler
  check: a household Collection still needs a manager Device, a private Collection needs its
  owner Profile. Player-bound displays are refused either way. Another Profile's private
  Collection answers "unknown collection" on every read and mutation.
- Web viewer: create defaults to private, the Collection list separates "Mine" from
  household Collections, the Collection page offers "Use as cover", and the collage shows the
  cover first. A Library of image Media renders the Collection page as the photo grid.

## Non-goals

- Sharing a private Collection with other Profiles or Ambient Groups
  (PHOTOS-HOUSEHOLD-SHARE-1; a grant of a Collection to Profiles).
- tvOS add-to-album flow (beamfall-apple).
- My-Data export/delete of private Collections and clean-up when a Profile is removed; an
  orphaned private Collection stays invisible to everyone.
- Publishing a new wire contract version.
