# Record the retirement of BFKW v1 Offline Pack wrap issuance

Ticket: CORE-4781 (`queue:core:main`).

## Why

CORE-3809 added the capability-gated BFKW v2 wrap
(`BFOP-HPKE-MLKEM768-P256-HKDF-SHA256-A256GCM-v2`). Core writes v2 for every client that
advertises it and v1 (`BFOP-P256-HKDF-SHA256-A256GCM-v1`) only for clients that do not. Apple and
the android-ui kit now advertise v2. A v1 pack key is exposed to harvest-now-decrypt-later attacks,
so v1 issuance needs an end point. Without a recorded one, clients have no deadline to move to v2.

## What Changes

- Record the retirement point the owner set on 2026-12-20, "1.0 + two releases": the second Core
  release after 1.0 is the first release that does not write BFKW v1 envelopes.
- Until then, v1 issuance stays limited to clients that do not advertise v2.
- From that release on, a pack request without the v2 capability fails admission with a clear refusal
  instead of producing a v1 pack. Core implements that refusal in a later change, before that release.
- Reading, serving and unwrapping already-issued v1 packs is unaffected and has no end date in this
  change.

## Non-goals

- This change does not alter the v1 or v2 byte layout, vectors or validation.
- It does not rewrite existing v1 packs or set a date for v1 read support.
- The Android app's move to the v2 request is tracked separately in CORE-4860.

## Failure modes

- The retirement release is misread (for example, patch releases counted or not). Task 2.3 binds it to a concrete Core version number before any enforcement ships.
- A client still sends only v1 at the retirement release. Its new pack requests fail admission with a refusal naming the v2 suite; its existing packs keep working.

## Acceptance evidence

- `openspec validate core-4781-retire-v1-offline-pack-wrap --strict` passes.
- The owner decision ("1.0 + two releases", 2026-12-20) is recorded on CORE-4781.

## Rollback

This change records a decision and alters no code. Revert this change, or record a new retirement point in a later change; no data or client state depends on it.
