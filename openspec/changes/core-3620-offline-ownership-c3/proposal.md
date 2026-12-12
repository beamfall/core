# Offline ownership C3: Offline Pack owner, pack generation, clientKey and Device on the pack list, typed revoke answers

Tickets: CORE-3620 (`queue:core:main`), anchor CORE-3574. Design: beamfall-android
`openspec/changes/android-offline-ownership/design.md` rule C9.

## Why

An Offline Pack build is admitted, queued and sealed at different times. A deletion of the owner's
data between admission and seal can leave a pack built from data the owner deleted, and a client
that retries a create after a lost answer starts a second build of the same thing. A client also
cannot tell which Device a listed pack belongs to, or tell "already revoked" from "never existed".

This slice (C3) gives each owner one random pack generation, replaced by every deletion of the
owner's pack rows, and makes create, build and seal name it.

## What changes

- **Catalog migration `0166_offline_pack_owner_generation.sql`**:
  - `offline_pack` gains `owner_id` (backfilled from `profile`) and `client_key`.
  - `offline_pack_build` gains `owner_id`, `client_key` and `pack_generation`, backfilled.
  - `offline_pack_owner_generation(owner_id, generation)`: one random generation per owner, seeded
    for every Profile and removed by a trigger when the Profile is deleted.
  - Schema freeze count bumped to 154.
- **Generation lifecycle (C9)**: the footprint deletion that removes an owner's pack rows replaces
  the generation in the same catalog transaction. A missing generation matches nothing.
- **Create**: `createOfflinePack` takes optional `clientKey` (at most 128 bytes) and
  `expectedPackGeneration`. An expected generation that is not current answers
  `PACK_GENERATION_MISMATCH` and builds nothing. A keyed create records its building row in the
  generation-checked transaction before its job is queued; the same `clientKey` on the same Profile
  and Device returns that Device's building row, and a different key never joins another build.
- **Build and seal**: a build records its generation; restart and seal require it to be current,
  otherwise the build ends and writes nothing. Legacy queued jobs take the generation of their
  pending row, and end when it is gone.
- **Answers**: `offlinePacks` entries carry `deviceID` and `clientKey`. `offlineOwner` and
  `deleteMyEngagement` answer `packGeneration`. Revoking an already revoked or expired pack changes
  nothing; revoking an unknown pack answers `OFFLINE_PACK_NOT_FOUND`.
- **Pack list with its generation (C9, W3)**: a new root query `offlinePackList` answers
  `{ packGeneration, items }`, where `items` are the `offlinePacks` entries. The generation and the
  rows are read in one catalog write transaction, so a deletion, which replaces the generation in its
  own catalog transaction, lands before or after the whole answer and never between its parts.
- **Session protocol 3**: `deviceSession.protocol` is 3, with contract notes. The wire goldens are
  regenerated and `client-core-wire` 3.46.0 is published (additive minor).

## Wire shape for the list's pack generation

C9 says the `offlinePacks` answer and `offlineOwner` both carry the pack generation, and W3 asks for
one complete, unpaginated list that carries it. The choice is a new root query, `offlinePackList:
OfflinePackList { packGeneration: String, items: [OfflinePack] }`, with `offlinePacks` left as the
bare list. Why:

- Turning `offlinePacks` from a list into an object is a breaking change for every pinned client;
  the wire contract's additive check refuses it without a major version.
- A generation on each entry cannot carry the generation of an empty list, and an empty list after
  a deletion is exactly the answer a client must reconcile against.
- Reading `offlineOwner` and `offlinePacks` in one request is two store reads; a deletion can land
  between them.
- Core already pairs a bare list with an envelope when a list needs list-level state:
  `liveSources` and `liveSourcePage { items, version, ... }`; `bookmarks` and `searchResult` answer
  `{ items, ... }`. The name says List, not Page, because the answer is complete and has no cursor.

## Non-goals

- The consumer repins to 3.46.0 (each consumer repo lands its own, before this change lands).
- Client kit or app changes.
- Changing list filtering: lists stay keyed by Profile, which maps 1:1 to an owner whose deleted IDs
  are retired.

## Acceptance evidence

- Focused Go tests in `internal/store`, `internal/offlinepack` and `internal/graph` covering: a
  build that would seal after its Profile was deleted is listed for no Profile; building builds are
  listed from create with Device and clientKey; a create under an old generation is refused and
  builds nothing; a build admitted before a deletion seals nothing after it; a create with another
  clientKey starts its own build; a second revoke changes nothing; revoking an unknown pack answers
  the typed reason; the issue answer is at protocol 3; `offlinePackList` carries the generation on
  an empty list and the new one after a deletion; a deletion started between the list's generation
  read and its row reads waits for the list's transaction (red when the rows are read after it).
- Regenerated wire contract goldens and the published `wire-contract-v3.46.0.json`.

## Rollback

The catalog migration is append-only. Every new argument is optional and every new field additive,
so clients that do not send them behave as before. Reverting after migration requires restoring a
pre-migration backup.
