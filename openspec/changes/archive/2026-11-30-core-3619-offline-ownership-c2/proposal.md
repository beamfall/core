# Offline ownership C2: history token, reportPlayback event ledger, deleteMyEngagement token and offlineOwner

Tickets: CORE-3619 (`queue:core:main`), anchor CORE-3574. Design: beamfall-android
`openspec/changes/android-offline-ownership/design.md` rules C5 to C8 and C10.

## Why

A phone that plays offline sends its playback reports later, through an outbox. Core cannot tell
whether such a report was played before or after the owner deleted that history, so a late report
can restore deleted history, and a report sent twice can count twice. A deletion that is resumed
after a crash can also remove a report written after the deletion completed.

This slice (C2) gives core the order of report and deletion: one random history token per owner,
replaced by every deletion of that owner's history and named by every offline report and deletion.

## What changes

- **Events migration `0037_history_token.sql` (C5, C6)**:
  - `history_token(owner_id, token, tombstoned)`: one random token per owner ID.
  - `history_deletion_erased(operation_id, owner_id)`: deletion IDs whose events step committed.
  - `history_event_ledger(owner_id, device_id, event_id)`: applied report event IDs per owner and
    Device.
- **Token lifecycle (C5)**:
  - Every deletion of an owner's history (`deleteMyEngagement` scopes `all` and `media:<id>`, and
    the operator deletion) replaces the token in the events transaction that removes the history
    and records the deletion's operation ID as erased. A resumed deletion whose ID is recorded as
    erased skips its events step.
  - `DeleteProfile` tombstones the token (and drops the owner's ledger rows) in the events
    database before the catalog transaction deletes the Profile. A missing or tombstoned token
    matches nothing. The token lives in events.db, so a backup holds history and token together.
- **`reportPlayback` (C6, C10)**: optional `eventID` and `expectedHistoryToken`, sent together.
  - Core compares the token first: a stale, missing or tombstoned token answers
    `HISTORY_MISMATCH` before any other check and writes nothing. The compare repeats inside the
    events transaction that writes history.
  - In that transaction `eventID` is recorded in the ledger keyed by owner and Device. An event ID
    already there answers `duplicate: true` and writes nothing.
  - A late report is applied by its own arguments (playback ID, event time, position, played
    time, pause state) and counts toward the same play: play history keeps a keyed play together
    when its event times stay within the play gap, even if receipt was delayed.
  - Every refusal a retry cannot change (missing or invalid argument, unknown or hidden Media)
    carries reason `REPORT_REJECTED` with its existing code. Presence is not compared.
- **`deleteMyEngagement` (C7)**: optional `expectedHistoryToken`, compared before the PIN check
  (a mismatch counts no attempt) and again under the deletion's writer lock and in the events
  transaction that replaces the token. The answer carries the new `historyToken`.
- **`offlineOwner` query (C8)**: returns `ownerID` and `historyToken` for the session's Profile,
  creating the token on first read.
- **Reasons (C10)**: `HISTORY_MISMATCH` and `REPORT_REJECTED` join the GraphQL reason vocabulary.
- **Protocol 2 (C4)**: the device session issue answer reports `protocol: 2`.
- **Additive wire contract**: `client-core-wire` `3.12.0` (new arguments, fields, query, reasons,
  protocol 2). Consumers (web, apple, android, windows) repin before core's registry pin lands;
  this slice does not move `contracts/registry.json`.

## Non-goals

- Pack generation, Offline Pack owner IDs, `clientKey` and protocol 3 (slice C3 / CORE-3620).
- `replayOfflineEngagement` changes (C6 does not use it).
- The /v1 progress route and player-bound sessions do not take event IDs or tokens; a
  player-bound report naming them is refused with `REPORT_REJECTED`.
- Client kit or app changes.

## Acceptance evidence

- Focused Go tests in `internal/store` and `internal/graph` covering: report and deletion in either
  order never record the older report; every deletion scope and the operator deletion replace the
  token once; a resumed deletion neither replaces the token nor removes a report written under the
  new one; a report sent twice is applied once (ledger per owner and Device); a final report a day
  late counts toward the same play with its event time; a mismatched deletion counts no PIN attempt;
  a report for a deleted owner is refused; a report for removed Media answers `REPORT_REJECTED`, and
  `HISTORY_MISMATCH` when its token is also stale; the issue answer at level 2.
- Wire contract goldens and published `wire-contract-v3.12.0.json`.

## Rollback

The events migration is append-only. Every new argument and field is optional, so clients that do
not send them behave as before. Reverting after migration requires restoring a pre-migration backup.
