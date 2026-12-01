# CORE-3511: close the encrypted-Library expression gaps left after CORE-0706

## Why

CORE-3511 lists nine gaps that stayed open after the CORE-0706 stack7 landing. Encrypted Library
data must stay on its own plane, fail closed when sealed, and never leak plaintext into the shared
catalog, events DB or Activity rows.

## What Changes

- File-scope suppression names its unmatched record, so it covers one file on one plane rather
  than every Library (gap 1).
- `MediaMetadataProvenanceBatch` reads each unsealed plane as well as the catalog (gap 6).
- A failed artwork fetch is retried with capped exponential backoff. The retry is driven by a
  periodic replay instead of a one-shot pass at startup. Migrations catalog 0167 and
  encrypted_library 0031 add `attempts` and `next_attempt_at_ms` plus a due index (gap 3).
- Fix Match reads and applies are served for Encrypted Library Media from the owning plane. A
  sealed plane hides the Media. The `fix_match.encrypted_library` string is removed (gap 4).
- The `fixMatch` mutation takes an optional client `requestID`. A retry replays the committed
  revision once. Reusing the ID for a different intent returns `CONFLICT`. The web client sends
  one ID per intent (gap 5). The wire goldens are regenerated. No new wire version is published.
- Profile erasure clears `actor_profile_id` on identification revisions and suppressions in the
  catalog and in every unsealed plane, through an erasure-only trigger exception (gap 9).
- Gap 2 (no OpenSpec change for the store work) is covered by
  `core-0706-private-ingest-plane` and by this change.
- Gaps 7 and 8 (encrypted Subscriptions, and feed polling with downloads) are split to
  CORE-3811. They need their own design for enclosures without plaintext at rest, job-payload
  privacy, retention and unsubscribe cascades. Until that lands, both stay refused and fail closed.

## Impact

- Core: `internal/store`, `internal/identify`, `internal/graph`, `internal/app`, `internal/l10n`.
- Web: Fix Match request ID (`manage.ts`, `AssignPanel.tsx`) and the suppression UI.
- Migrations: catalog 0167 and encrypted_library 0031.
