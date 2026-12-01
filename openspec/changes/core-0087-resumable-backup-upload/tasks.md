## 1. Store

- [x] 1.1 Append catalog migration 0161 with the `backup_upload_session` table.
- [x] 1.2 Create or resume sessions by asset identity; dedupe already backed-up Media.
- [x] 1.3 Append chunks durably in order; accept idempotent resends; reconcile staged parts on reopen.
- [x] 1.4 Finalize through backup ingest with an expected fingerprint; discard on mismatch.
- [x] 1.5 Expire and sweep sessions with staged media uploads; per-Profile cap, size limit, quota
      and headroom reservation.

## 2. Server

- [x] 2.1 Add the five `/v1/backups/{libraryID}/uploads` routes to the v1 contract and handler.
- [x] 2.2 Parse `Content-Range` and `Upload-Offset`, require `Upload-Chunk-SHA256`, map errors and
      set `Upload-Offset` / `Upload-Length`.
- [x] 2.3 Keep the hostile-image gate at finalize.
- [x] 2.4 Document the routes in OpenAPI and regenerate the API docs and wire goldens.

## 3. Tests

- [x] 3.1 Store: interrupted upload resumed across a restart, ordering and checksums, hash
      mismatch, limits and expiry, per-Profile cap, an asset above one chunk.
- [x] 3.2 HTTP: credentials, create and resume status codes, range parsing, error mapping, image gate.
- [x] 3.3 Store: a chunk offset whose end wraps past MaxInt64 is rejected as out of range, and the
      expiry sweep stays on the `(state, expires_at_ms)` index.

## 4. Follow-up

- [ ] 4.1 Owner security decision on accepting device upload grants for Photo Backup Libraries.
- [x] 4.2 Encrypt staged parts at rest.
- [ ] 4.3 iOS and Android backup importers adopt the session routes.
- [ ] 4.4 Publish a wire contract version carrying the new operations.
