# Resumable camera-backup upload sessions

Ticket: CORE-0087 (`queue:core:main`), PHOTOPAR-9B-RESUME-1.

## Why

Camera backup uploads go through `POST /v1/backups/media`, one multipart request per asset. A
large video on a phone that loses signal or gets suspended starts over from byte zero, and a
client cannot tell how much the server already holds.

## What Changes

- New v1 routes on the backup surface, all requiring a Profile-bound `backup` scoped key:
  - `POST /v1/backups/{libraryID}/uploads` creates or resumes a session for one asset, declared
    by its SHA-256, size (at most 64 GiB) and content type. The same asset returns the same
    session, and an asset already backed up returns a complete, deduplicated session.
  - `GET` (and `HEAD`) `/v1/backups/{libraryID}/uploads/{uploadID}` reports the committed offset
    in the body and in `Upload-Offset` / `Upload-Length`.
  - `PUT /v1/backups/{libraryID}/uploads/{uploadID}` appends a chunk of at most 64 MiB placed by
    `Content-Range` or `Upload-Offset`, with a required `Upload-Chunk-SHA256`. A chunk is hashed
    and fsynced before its offset is committed; an already committed range is accepted again
    only with the same hash.
  - `POST /v1/backups/{libraryID}/uploads/{uploadID}/finalize` checks the whole-asset SHA-256,
    applies the hostile-image gate, then encrypts and registers the Media through the existing
    backup ingest path.
  - `DELETE /v1/backups/{libraryID}/uploads/{uploadID}` cancels a session.
- Sessions expire 24 hours after their last accepted chunk and are swept with staged media
  uploads. A Profile may hold 32 open sessions. Open sessions reserve their declared size against
  the backup quota and disk headroom.
- Catalog migration 0161 adds the `backup_upload_session` table.
- The wire contract golden gains the five operations; no wire version is published here.
- Staged chunks, and the scratch copy `POST /v1/backups/media` writes, are encrypted at rest under
  the Library's media key, one fresh nonce per object, and authenticated on reassembly. A sealed
  or unprovisioned Library key returns 423 and stages nothing. The multipart route's API is
  otherwise unchanged.

## Deferred

- Device upload grants (CORE-3807) refuse Encrypted and Custodial Libraries, and Photo Backup
  Libraries are both, so these routes use the backup scoped key rather than a grant. Accepting a
  grant here needs an owner security decision.
- Client adoption in the iOS and Android backup importers.
