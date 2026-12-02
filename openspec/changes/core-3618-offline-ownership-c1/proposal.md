# Offline ownership C1: Profile owner IDs, retired Profile IDs, session issue route and fixed sessions

Tickets: CORE-3618 (`queue:core:main`), anchor CORE-3574.

## Why

In-place `switchProfile` rebinds an existing session to another Profile without changing the session
ID. When a switch answer is lost after core commits it, a mobile client cannot know which Profile
its session acts on, and a deleted Profile's ID can be issued again to a later Profile.

This slice (C1) eliminates the moving session for clients that adopt fixed sessions: every Profile
gets an immutable random owner ID, deleted Profile IDs are retired and never reused, and one new
REST route issues a Profile-fixed session and returns its owner ID and protocol level in the same
answer. In-place `switchProfile` stays intact for web, Apple and Android TV.

## What changes

- **Migration `0143_profile_owner_and_fixed_session.sql` (C1, C3)**:
  - Adds `profile.owner_id` (unique, immutable, randomly populated for existing and newly created
    Profiles).
  - Adds `retired_profile_id` and records deleted Profile IDs and owner IDs inside `DeleteProfile`'s
    catalog transaction. Profile creation skips retired IDs alongside live ones, and database
    triggers prevent reusing a retired Profile ID or mutating an owner ID.
  - Adds `auth_session.profile_fixed` and database triggers rejecting any `UPDATE` of `profile_id`
    or clearing of `profile_fixed` on a fixed session.
- **Request scope (C1)**: `auth.Scope` carries `OwnerID` beside `ProfileID` and `SessionFixed` for
  fixed sessions.
- **Session issue route `POST /api/device/session` (C2, C4, C10)**:
  - Authenticated by `X-Beamfall-Device` and `X-Beamfall-Device-Secret`.
  - Optional JSON body `{ "replaces": "<sessionID>", "enter": { "profileID": "...", "pin": "..." } }`.
  - In one catalog transaction: checks Device secret and revocation; refuses a Device with no
    session, player-bound or not; compares `replaces` against the Device's current session
    (returning `SESSION_REPLACED` before any PIN check and counting no PIN attempt; `enter` requires
    `replaces`; a present `replaces` must name a session); when `enter` names an adult Profile,
    atomically reserves an attempt on the same per-Profile, per-Device entry-PIN lane as
    `switchProfile` before applying the entry-PIN rule; deletes the Device's other enrolled sessions and inserts
    a new fixed session with a new ID and Reveal locked; ends replaced sessions' transcodes and
    drops their stream tokens, playback grants and party screens as session termination does.
  - Returns `{ sessionID, sessionExpiresAt, deviceID, deviceRole, profileID, ownerID, protocol }`
    with `protocol: 1` (no history token or pack generation).
  - Refuses with a JSON body `{ error, code, reason }` whose `reason` is one of a closed vocabulary
    published in the wire contract: `INVALID_REQUEST` (400), `THROTTLED` (429),
    `DEVICE_SECRET_INVALID`, `DEVICE_REVOKED`, `NO_DEVICE_SESSION` (401), `SESSION_REPLACED` (409),
    `DEVICE_PLAYER_BOUND`, `PROFILE_DISABLED`, `PROFILE_PIN_REQUIRED`, `PROFILE_PIN_INCORRECT` (403),
    `PROFILE_NOT_FOUND` (404) and `PROFILE_PIN_THROTTLED` (429).
- **Fixed sessions (C3)**: `switchProfile`, `SetSessionProfile` and `SetSessionProfileWithEntryPIN`
  refuse fixed sessions; all writers of `auth_session.profile_id` are listed and tested.
- **Additive wire contract (C4)**: Publishes `client-core-wire` minor version `3.6.0` with the
  `deviceSession` contract section and management route entry. Consumers repin before core's
  registry pin lands.

## Non-goals

- History tokens, `offlineOwner`, `reportPlayback` event IDs/tokens, `deleteMyEngagement` token
  checking (slice C2 / CORE-3619).
- Offline Pack owner IDs, pack generation, `clientKey`, and list/revoke changes (slice C3 /
  CORE-3620).
- Client kit or mobile/TV app changes (slices K1-K3, A1-A4).
- Retiring Profile IDs deleted prior to migration 0143 (CORE-3627).
- Removing or changing in-place `switchProfile` for non-fixed sessions (web, Apple, Android TV).

## Failure modes

- Missing or invalid Device secret, revoked Device, or Device with no session: refused with HTTP 401
  and the exact typed reason (`DEVICE_SECRET_INVALID`, `DEVICE_REVOKED`, `NO_DEVICE_SESSION`),
  leaving existing sessions untouched.
- `replaces` mismatch: refused with HTTP 409 `SESSION_REPLACED` before PIN verification, counting
  zero PIN attempts and leaving the current session untouched.
- `enter` without `replaces`; an empty, blank or null `replaces`; a null `enter`; a body that is not
  a JSON object (top-level `null` included); or a malformed or oversized body:
  refused with HTTP 400 `INVALID_REQUEST` before PIN verification, counting zero PIN attempts.
- A storage failure while checking the Device: HTTP 500, never a credential refusal.
- Repeated Device secret failures from one source address: refused with HTTP 429 `THROTTLED`. Each
  request reserves a failure on the source lane atomically before the secret check, so parallel
  guesses cannot exceed the free attempts; a proven secret resets the lane.
- A player-bound Device entering a Profile other than its bound Player Profile: refused with HTTP
  403 `DEVICE_PLAYER_BOUND`.
- Deleted, unknown or player-kind target Profile: refused with HTTP 404 `PROFILE_NOT_FOUND`,
  counting zero PIN attempts.
- Wrong, missing or throttled entry PIN on an adult target Profile: refused with HTTP 403/429 and
  typed PIN reason, leaving the current session untouched.
- `switchProfile` or any `auth_session.profile_id` writer on a fixed session: refused fail-closed at
  the handler, store and SQLite trigger layers.
- Older binary opening a migrated database: refused by the monotonic migration version check.

## Acceptance evidence

- Focused Go tests in `internal/store`, `internal/auth`, `internal/pairing`, `internal/graph` and
  `internal/server` covering every acceptance criterion:
  - Deleted Profile ID not reused and new Profile gets a distinct owner ID.
  - Request admitted before Profile deletion writes nothing for a later Profile.
  - `enter` for a deleted Profile is refused.
  - `replaces` mismatch is refused before PIN check and counts no attempt.
  - Delayed switch after A->C->A is refused.
  - Recovery keeps the Profile and never hands back an earlier session.
  - Fixed session cannot be moved by `switchProfile`, any store writer, or SQL update; non-fixed
    `switchProfile` still works.
  - Profile deletion ends fixed and non-fixed sessions.
  - Device-keyed state survives issuing a new session.
  - Issue answer at protocol level 1 carries the exact 7 fields and typed refusals.
- Wire contract goldens, published `wire-contract-v3.6.0.json`, checksum manifest and conformance
  tests green.

## Rollback

Migration `0143_profile_owner_and_fixed_session.sql` is append-only; an older binary refuses a
migrated database as required by C4. Wire changes are strictly additive (`client-core-wire` 3.6.0);
clients that do not call `POST /api/device/session` continue using in-place `switchProfile` without
change. Reverting before any client depends on protocol 1 requires restoring a pre-migration backup.
