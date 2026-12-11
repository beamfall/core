-- CORE-2988: mirrors catalog 0166 in the owning Library plane: read shares of
-- a private Collection to household Profiles and to shared (ambient) screens.
CREATE TABLE IF NOT EXISTS collection_share (
  collection_id      TEXT    NOT NULL REFERENCES collection(id) ON DELETE CASCADE,
  grantee_kind       TEXT    NOT NULL CHECK (grantee_kind IN ('profile', 'ambient')),
  grantee_profile_id TEXT    NOT NULL DEFAULT '',
  actor_profile_id   TEXT    NOT NULL,
  created_at_ms      INTEGER NOT NULL,
  PRIMARY KEY (collection_id, grantee_kind, grantee_profile_id),
  CHECK ((grantee_kind = 'profile') = (grantee_profile_id <> ''))
);

CREATE INDEX IF NOT EXISTS collection_share_grantee_idx
  ON collection_share(grantee_kind, grantee_profile_id, collection_id);
