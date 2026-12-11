# Favourite an album or an artist

Ticket: CORE-3322 (`queue:core:main`).

## Why

`setFavorite(mediaID)` writes `media_favorite`, which keys Media only. Albums and artists are
Entities, so a client has no way to favourite them, and the tvOS album and artist pages ship
without the heart pill their reference design carries.

## What Changes

- New events table `entity_favorite(profile_id, entity_id, favorited_at_ms)` (events migration
  0038), indexed by Profile and recency. `media_favorite` is unchanged: retention keep, mute,
  version merge, prune and Subscription retention key it, and an Entity favourite is not a
  retention keep.
- New `setItemFavorite(mediaID | entityID, favorite)` mutation returning `ItemStateInfo`, with the
  same argument shape as `setWatchlisted`. The Media kind writes `media_favorite` exactly as
  `setFavorite` does; the Entity kind writes `entity_favorite`. Both check visibility under the
  caller's Library filter before setting and before clearing, so a hidden Entity and a missing
  one read the same, and a player Profile is refused. `setFavorite(mediaID)` stays.
- `ItemStateInfo.favorite` reports the Profile's favourite for the Media or Entity.
- The favorites Source lists favourited Media and Entities together, most recent first. Entities
  the caller cannot see are dropped, so a restricted Profile never sees them.
- Lifecycle: Profile delete erases a Profile's Entity favourites; the engagement orphan sweep
  prunes favourites of Entities that left every catalog plane; a title-fold merge carries them
  to the surviving Entity; the My Data export lists the visible ones (`entityFavorites`).
- Additive wire change: client-core-wire 3.28.0.

## Non-goals

- Client hearts on the tvOS and web album and artist pages (follow-up client tickets).
- The export-format-v1 archive contract.
- Playlist favourites.
