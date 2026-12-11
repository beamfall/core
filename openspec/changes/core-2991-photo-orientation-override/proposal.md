# Rotate a photo without touching the original file

Ticket: CORE-2991 (`queue:core:main`). Design: `core-private/docs/design/photos.md` §5.2.

## Why

A photo whose EXIF orientation is missing or wrong shows sideways everywhere. Owners need to
turn it, and Beamfall never rewrites a Library file.

## What Changes

- New table `media_orientation_override(media_id, quarter_turns 1..3, updated_at_ms)` in the
  catalog and encrypted-library planes (catalog migration 0169, encrypted_library 0030). It is
  separate from the Media row, so a rescan's field rewrite cannot drop it.
- Poster and `w400`/`w1920` derivatives apply the override after EXIF orientation. Their
  source-fingerprint stamp carries the turn count, so a rotation rebuilds them and an unchanged
  rescan does not.
- New manager-gated `rotateMedia(mediaID, quarterTurns)` mutation, `quarterTurns` in -3..3 and
  not zero, added to the stored value modulo four. Photos only. Returns the Media.
- Additive wire change: client-core-wire 3.27.0.

## Non-goals

- Web console rotate controls (follow-up).
- Reading the override as a Media field.
- Rotating the original file or playing back an original with the turn applied.
