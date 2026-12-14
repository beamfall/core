# Backup Resumable Upload v1

Core owns this contract for resumable camera-backup clients (`/v1/backups/{libraryID}/uploads`).
It is separate from `contracts/backup/capture-upload/v1` (which covers the legacy multipart `/v1/backups/media` endpoint).

## Live Photo pairing and original-image formats

- `finalizeBackupUpload` (`POST /v1/backups/{libraryID}/uploads/{uploadID}/finalize`) accepts optional `pairingKey` and `partRole` (`""` for still/ordinary media, `"motion"` for the companion clip). Both still-first and motion-first orderings, retries, and already-deduplicated re-offers resolve to one paired `mediaID`.
- Original `image/heic`, `image/heif`, and supported RAW (`image/x-adobe-dng`, CR2/CR3, NEF/NRW, ARW, ORF, RW2, PEF, SRW, 3FR, TIFF) uploads are validated via bounded prefix inspection without transcoding or MIME relabeling.
- Unsupported image types (rejected at create) and hostile/malformed images (rejected at finalize with session discard) return `400` and never authorize phone deletion (`deleteAfterBackup.authorized: false`).
