# History fence: ignore unguarded reports from before an erasure

Ticket: CORE-3838 (`queue:core:main`). Builds on CORE-3628 (purge and restore fence).

## Why

CORE-3628 fences guarded reports, the ones that name a history token. Two report paths carry no
token and were not fenced:

- `replayOfflineEngagement` (`ApplyOfflineEngagementEvent`), used by the Apple clients.
- `reportPlayback` with a client `eventTimeMS` and no `expectedHistoryToken`, used by the Android
  offline queue, which sends the played-at time as the event time.

A purge also deletes the offline replay ledger rows for the Media, and a history deletion deletes
the Profile's, so a resend is not a duplicate. A phone that played a Media offline could therefore
bring erased history back: it plays at t0, the Media is purged at t1 (or the owner deletes history
at t1), the same content is imported again, and the phone replays the t0 play. Tests reproduce
this on both paths with the check disabled.

## What changes

- An unguarded report with an event time is ignored when that time is at or before the purge
  fence of its Media, the all-Media fence, or the owner's newest history deletion. The check runs
  in the events transaction of both paths. A report with no event time is stamped by the server on
  arrival and is unaffected.
- `replayOfflineEngagement` answers `rejected` with the reason "played before this history was
  erased" and writes no ledger row. `reportPlayback` answers success and writes nothing, so the
  client's queue drains. Neither fires the watched observer.
- `ApplyOfflineEngagementEvent` now also refuses a Profile whose history owner is tombstoned,
  as `reportPlayback` already did; the replay answers `rejected`.
- A purge now always writes its fence, including when no owner holds a token. A fence is kept per
  Media for the unguarded replay window of 180 days. The server sets no maximum age on an offline
  event; the Android queue drops events after 30 days and an offline pack grant lasts 30 days, and
  180 days matches the guarded report ledger. Past the window, fences no live token can still
  match are folded into one all-Media fence that carries the newest folded stamp, so the table
  stays bounded and no report a fence ignored is admitted later.
- The purge of a sealed Encrypted Library, whose Media IDs core cannot read, writes the all-Media
  fence as well as replacing every live token.
- No migration, wire or schema change. Fences stay in `history_deletion_erased`.

## Media IDs after a re-import

A Media ID comes from the content fingerprint, so importing the same bytes again gives the same
ID and the fence, which is keyed by Media ID, applies. Where the new copy gets a different ID
(a split item whose ID is salted, or manual and provisional Media), the replay names the old ID,
which no longer exists: `replayOfflineEngagement` and `reportPlayback` both reject it as
unknown media, so nothing is recorded against the new copy.

## Limits

- The check trusts the client's event time, in epoch milliseconds as every shipped client sends
  it. A device clock that runs ahead can date a play after the purge and be admitted; one that
  runs behind has its plays ignored until it passes the erasure time.
- The deletion check is per owner, like the history token: deleting one Media's history ignores
  the owner's unguarded reports for any Media from before the deletion.
- After fences fold, an unguarded report older than the folded stamp is ignored for every Media.
- A restore or rollback replaces live tokens but writes no all-Media fence, so an unguarded
  report from before a deletion the restore forgot is admitted. Player-bound attribution writes
  and history imports are not fenced by event time. These are left for follow-up tickets.
