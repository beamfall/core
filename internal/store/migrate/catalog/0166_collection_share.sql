-- CORE-2988: read shares of a private Collection (CORE-2992). Each row lets
-- one grantee see the Collection: grantee_kind 'profile' names a household
-- Profile in grantee_profile_id; 'ambient' (grantee_profile_id '') lets shared
-- screens (player-bound Devices and Ambient queues) show it. A share never
-- grants edits, never widens Library access, Reveal or Sealed visibility of
-- the members, and a household Collection (owner_profile_id NULL) has none.
-- Deleting the Collection drops its shares; no foreign key to Profile, so a
-- removed grantee's row is inert.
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
