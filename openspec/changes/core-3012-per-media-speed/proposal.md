# Per-book speed across devices

Ticket: CORE-3012 (`queue:core:main`). Design: `core-private/docs/design/audiobooks.md` §5.3,
§8.2 (NEW-AB05) and §9 decision 4. Extends CORE-2960's speed store.

## Why

A listener who plays one book at 1.75× and another at 1.2× has to reset the speed every time they
switch, and again on every other device. CORE-2960 roams a global speed and a per-container
override through Profile client prefs, but a book is a Media, not a container: its container is
its series, so the override is per series, never per book. Apple and Android keep a per-book speed
only in local memory.

## What Changes

- **Store:** no new table or field. The speed for one Media is one more Profile client pref,
  `playback.speed.media.<Media ID>` (ID URL-encoded with `encodeURIComponent`), in the existing
  `profile_client_prefs` store. It is Profile-scoped, read by every session of the Profile and
  cleared by writing an empty value. The value is the canonical speed CORE-2960 uses: a decimal
  from `0.5` to `3` ("1.75", "2").
- **Resolution, on every client:** the item's Media key, then the container override
  (`playback.speed.container.<Entity ID>`), then `playback.speed-default`, then 1.0. A malformed
  or out-of-range value falls to the next level.
- **Web writes:** on resumable audio (`timeline.resumableAudio`, so books and episodes), a chosen
  speed goes to the item's Media key unless the container toggle is on. The Profile default no
  longer moves when a book's speed changes, so other books keep it; it is still set in Profile
  Settings. Turning the container toggle on moves the item's speed to the container key and
  clears its Media key; turning it off clears the container key and keeps the speed for this item.
  Other audio keeps CORE-2960's behaviour.

## API for native clients

Both operations exist today; nothing on the wire changes.

```graphql
query ClientPrefs { clientPrefs { key value updatedAt } }
mutation SetClientPref($key: String!, $value: String!) { setClientPref(key: $key, value: $value) { key } }
```

Read `clientPrefs` once per Profile session and resolve with the order above. Write the Media key
with the chosen speed; write `""` to clear it. Keys over 200 characters are refused; skip the
Media level for such an ID. Values are opaque to the server.

## Non-goals

- A typed GraphQL field or a server-side resolver: the speed stays an opaque client pref, as
  CORE-2960 decided, so no ADR, wire version or contract pin moves.
- Publishing the speed keys in `contracts/listening-playback`: that is a contract version bump for
  the landing owner (see tasks).
- Apple and Android legs: separate tickets.

## Failure modes

- A failed write leaves the speed in effect on this page only, as for CORE-2960.
- An older client ignores the Media key and plays the book at the container or default speed.

## Acceptance evidence

- `go test ./internal/store -run TestMediaSpeedPrefsAreScopedPerProfile`.
- vitest: `listening.test.ts` (resolution order) and `PlayerPage.test.tsx` (a resumable audio
  item writes its Media key and leaves the default alone).

## Rollback

Revert the change. Stored Media keys are inert without the client code.
