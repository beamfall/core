-- CORE-4450: a Profile's own preferences over Live Source channels: starred,
-- hidden and a custom position. Keyed by Profile and Media id (a Live Source's
-- Media); a row exists only while it differs from the defaults. Read by the
-- Profile's own lineup view and removed with the Profile or the Media.
CREATE TABLE live_channel_pref (
  profile_id TEXT NOT NULL,
  media_id TEXT NOT NULL,
  favorite INTEGER NOT NULL DEFAULT 0 CHECK (favorite IN (0, 1)),
  hidden INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
  position INTEGER CHECK (position IS NULL OR position >= 0),
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (profile_id, media_id)
);

CREATE INDEX live_channel_pref_media ON live_channel_pref(media_id);
