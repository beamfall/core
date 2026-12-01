# Assign media: combine, split and reorder Parts

Ticket: CORE-3137 (`queue:core:main`), core part. The web console controls are CORE-3138.

## Why

A movie or audiobook spread over several discs or folders is often catalogued as several Media.
A manager has no way to join them into one multi-Part Media, to split a wrong grouping back out,
or to fix the order the Parts play in. A rescan must not undo the fix, and every change must be
recoverable (ADR-0068 §B, amendment H).

## What Changes

- Manager Session mutations `combineMedia(targetMediaID, sourceMediaIDs)`,
  `splitMedia(mediaID, partIDs)` and `reorderParts(mediaID, partIDs)`, each returning a
  `BatchResultInfo`. A Part ID is the file's content fingerprint.
- Each edit pins the Parts it touches (`media_file.part_pinned`, catalog migration 0164 and
  encrypted_library 0028) and records an undoable `op_batch` journal. `undoBatch` reverses it.
- Combine trashes each source Media, maps its resume point onto the combined timeline (target
  duration plus source position) and moves queue entries and Collection/Tag membership to the
  target. A trashed combine source is not restorable on its own while its Parts live elsewhere.
- Split moves the named Parts out, restoring the original source Media when they came from a
  combine, otherwise creating a new Media.
- A rescan refreshes a pinned file's path and hashes but never regroups or reorders it.
- Activity action `media.parts_edit` audits each edit.

## Impact

- Code: `internal/store` (media_parts_edit.go, media_parts_pin.go, trash.go, bulk_edit.go),
  `internal/scan` (pinned-file refresh), `internal/graph` (three mutations).
- Wire: three new mutations; schema and wire goldens regenerated. No wire version is published
  in this change.
- Encrypted Libraries are refused for now.
