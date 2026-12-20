# Record the dated retirement of BFKW v1 Offline Pack wrap issuance

Ticket: CORE-4781 (`queue:core:main`).

## Why

CORE-3809 added the capability-gated BFKW v2 wrap
(`BFOP-HPKE-MLKEM768-P256-HKDF-SHA256-A256GCM-v2`). Core writes v2 for every client that
advertises it and v1 (`BFOP-P256-HKDF-SHA256-A256GCM-v1`) only for clients that do not. Apple and
the android-ui kit now advertise v2. A v1 pack key is exposed to harvest-now-decrypt-later attacks,
so v1 issuance needs an end date. Without a recorded date, clients have no deadline to move to v2.

## What Changes

- Record `<DATE>` as the date after which Core stops writing BFKW v1 envelopes.
- Until that date, v1 issuance stays limited to clients that do not advertise v2.
- After that date, a pack request without the v2 capability fails admission with a clear refusal
  instead of producing a v1 pack. Core implements that refusal in a later change, before the date.
- Reading, serving and unwrapping already-issued v1 packs is unaffected and has no end date in this
  change.

## Non-goals

- This change does not alter the v1 or v2 byte layout, vectors or validation.
- It does not rewrite existing v1 packs or set a date for v1 read support.
- The Android app's move to the v2 request is tracked separately in CORE-4860.
