# History token: fence a purged Media and a restored database

Ticket: CORE-3628 (`queue:core:main`). Follows CORE-3619 (offline ownership C2).

## Why

An offline report proves it was observed after the last history deletion by naming the owner's
history token. Two operations remove history without replacing that token:

- A Media purge deletes the Media's history. Media IDs come from the content fingerprint, so a
  re-import yields the same Media ID, and a report observed before the purge still names the
  current token and is applied to the new row.
- A backup restore or rollback brings back the token as it was at backup time. A deletion made
  after the backup is forgotten, and a report observed before that deletion names the restored
  token.

Tests reproduce both admissions on the base code.

## What changes

- A Media purge records a purge fence for each purged Media ID in the events database before the
  catalog rows go. A guarded report for a fenced Media is refused as a history mismatch while the
  owner's token is no newer than the fence, and the refusal replaces that owner's token.
- The fence reuses `history_deletion_erased` (operation ID `media-purge:<Media ID>`, empty owner),
  so there is no migration. Fences no live token can still match are removed by the next purge.
- Purging a sealed Encrypted Library, whose Media IDs core cannot read, replaces every live token.
- A restore or rollback replaces every live history token in the staged events database before it
  is published. Tombstones stay. The restore drill checksums `history_token` without the token
  and `updated_at_ms` of live rows, and expects `offline_pack_download_grant` to be empty.
- Every token issued from now on (first token, deletion, fenced refusal, restore) is stamped no
  earlier than one millisecond after the newest purge fence, so a server clock that steps back
  cannot issue a token the fence still refuses.
- No wire or schema change. A client sees the existing `HISTORY_MISMATCH` and re-reads its owner.

## Limits

- The fence covers guarded reports only. Unguarded backdated replay, such as
  `ApplyOfflineEngagementEvent` or a playback report with an old event time and no token, is not
  fenced: a report observed before the purge can still be recorded against the re-imported Media.
  Fencing it by event time is a known gap tracked in a separate ticket and is not part of this
  change.
- A server-wide token refresh (a restore, or the purge of a sealed Encrypted Library) replaces
  every live token, so guarded reports a client queued under its old token are refused with
  `HISTORY_MISMATCH` and discarded, even when they were observed after the deletion they race.
- The fence is written in the events database before the catalog transaction that purges the
  Media commits. A crash between the two leaves a fence for a Media that still exists: the next
  guarded report for it is refused once with a spurious mismatch and the owner's token is
  replaced. This fails closed; it never admits a report the fence should refuse.
