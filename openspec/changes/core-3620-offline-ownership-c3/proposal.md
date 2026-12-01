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
- **Session protocol 3**: `deviceSession.protocol` is 3, with a contract note. The wire goldens are
  regenerated; the published wire contract version is not cut in this change.

## Non-goals

- Publishing a new `client-core-wire` version and the consumer repins (follow-up).
- Client kit or app changes.
- Changing list filtering: lists stay keyed by Profile, which maps 1:1 to an owner whose deleted IDs
  are retired.

## Acceptance evidence

- Focused Go tests in `internal/store`, `internal/offlinepack` and `internal/graph` covering: a
  build that would seal after its Profile was deleted is listed for no Profile; building builds are
  listed from create with Device and clientKey; a create under an old generation is refused and
  builds nothing; a build admitted before a deletion seals nothing after it; a create with another
  clientKey starts its own build; a second revoke changes nothing; revoking an unknown pack answers
  the typed reason; the issue answer is at protocol 3.
- Regenerated wire contract goldens.

## Rollback

The catalog migration is append-only. Every new argument is optional and every new field additive,
so clients that do not send them behave as before. Reverting after migration requires restoring a
pre-migration backup.
