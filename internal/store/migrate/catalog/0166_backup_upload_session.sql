-- CORE-0087: a resumable camera-backup upload session. One row per
-- (library, profile, sha256, size) so a client that lost its session ID can
-- create again and resume the same staged bytes. committed_bytes is the only
-- durable cursor: staged bytes past it are truncated on the next touch. A
-- complete row keeps the ingested media ID so a retried finalize or a
-- re-offered original answers without re-uploading. Titles and file names are
-- supplied at finalize and never stored here.
CREATE TABLE backup_upload_session (
  id TEXT PRIMARY KEY,
  library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
  profile_id TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
  content_type TEXT NOT NULL,
  committed_bytes INTEGER NOT NULL DEFAULT 0 CHECK (committed_bytes >= 0),
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'complete')),
  media_id TEXT NOT NULL DEFAULT '',
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  expires_at_ms INTEGER NOT NULL
);
CREATE UNIQUE INDEX backup_upload_session_identity
  ON backup_upload_session(library_id, profile_id, sha256, size_bytes);
CREATE INDEX backup_upload_session_expiry ON backup_upload_session(state, expires_at_ms);
