# Library metadata refresh keeps an Encrypted Library's cursor on its plane

Ticket: CORE-0706 (`queue:core:main`). Design: `ADR-0045` (dual catalog planes).

## Why

The durable Library-wide metadata refresh job (`library-metadata-refresh`) checkpoints by Media
ID. For an Encrypted Library it walks the private plane but wrote the last refreshed Media ID into
the shared `events.db` job checkpoint, so a private target ID reached the global jobs table.

## What Changes

- `Store.LibraryJobCursor` / `Store.SetLibraryJobCursor` keep a job's Media-ID cursor in the
  Encrypted Library plane's `encrypted_library_metadata` (key `library_job_cursor/<job ID>`); no
  migration. A plaintext Library reports no private plane and refuses a plane write
  (`ErrLibraryJobCursorShared`); a sealed plane returns `ErrEncryptedLibraryDBDisabled`.
- `identify.RefreshJobHandler` keeps only counts in the shared checkpoint for an Encrypted
  Library, moves the plane cursor after the checkpoint lands (a crash replays a batch, never skips
  one) and clears it when the walk finishes. Plaintext Libraries keep `last_id` as before.

## Non-goals

- Other sweeps that checkpoint Media IDs (artwork, entity enrichment, generated assets, skip
  detection, decode verification); filed as a follow-up ticket.
- Wire contract or GraphQL schema changes.
