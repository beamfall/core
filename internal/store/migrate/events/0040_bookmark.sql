-- CORE-3671: a Profile's bookmarks on Media, each a position and an optional
-- note. Keyed by Profile: every read and write names the session Profile, so
-- another Profile's id is indistinguishable from an unknown one. Listings read
-- one Media's bookmarks by position or every bookmark newest first.
CREATE TABLE bookmark (
  id TEXT PRIMARY KEY,
  profile_id TEXT NOT NULL,
  media_id TEXT NOT NULL,
  position_seconds REAL NOT NULL CHECK (position_seconds >= 0),
  note TEXT NOT NULL DEFAULT '' CHECK (length(CAST(note AS BLOB)) <= 1024),
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL
);

CREATE INDEX bookmark_profile_media ON bookmark(profile_id, media_id, position_seconds);
CREATE INDEX bookmark_profile_recent ON bookmark(profile_id, created_at_ms DESC, id);
CREATE INDEX bookmark_media ON bookmark(media_id);
