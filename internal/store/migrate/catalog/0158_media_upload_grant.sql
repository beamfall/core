-- CORE-3807: a device upload grant lets one enrolled device's session keep
-- staging and committing uploads into one Library, under one folder prefix,
-- after its Admin Session window lapses. Only the SHA-256 hash of the 256-bit
-- random secret is at rest; the token is shown once, when it is minted. Rows
-- are never deleted, so a revoked grant stays resolvable for the audit trail.
CREATE TABLE media_upload_grant (
  id TEXT PRIMARY KEY,
  secret_hash TEXT NOT NULL,
  library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
  path_prefix TEXT NOT NULL,
  session_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  profile_id TEXT NOT NULL,
  created_at_ms INTEGER NOT NULL,
  expires_at_ms INTEGER NOT NULL,
  last_used_at_ms INTEGER NOT NULL DEFAULT 0,
  revoked_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX media_upload_grant_created ON media_upload_grant(created_at_ms);
