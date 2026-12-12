-- CORE-3103: a managed sidecar is a subtitle the server stored under its own
-- data directory (a read-only share, a custodial or an Encrypted Library)
-- instead of beside the media file. managed_library_id names the Library that
-- owns it ('' for a sidecar a scan found beside the media). Its rel_path is
-- "managed/<id>.srt", which a scan never produces (scan rel_paths are base
-- names), and a scan's full replace of a fingerprint's sidecars keeps it.
ALTER TABLE media_file_sidecar_caption ADD COLUMN managed_library_id TEXT NOT NULL DEFAULT '' CHECK (length(managed_library_id) <= 256);
