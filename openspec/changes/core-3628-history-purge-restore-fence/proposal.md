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
  is published. Tombstones stay. The restore drill compares the row count of `history_token` and
  not its content.
- No wire or schema change. A client sees the existing `HISTORY_MISMATCH` and re-reads its owner.
