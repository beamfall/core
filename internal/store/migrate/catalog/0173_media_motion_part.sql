-- CORE-2987: a paired motion Part. A still Media (media_id) carries one short
-- motion file that lives in its own Media (motion_media_id); the pair reads as
-- one Media with a primary and a motion Part. The motion Media stays in the
-- catalog, so trashing the still shows it again and deleting either side drops
-- the pair through the cascade. pairing_key names the matching method
-- (basename), never a path.
CREATE TABLE IF NOT EXISTS media_motion_part (
  media_id TEXT NOT NULL PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  motion_media_id TEXT NOT NULL UNIQUE REFERENCES media(id) ON DELETE CASCADE,
  pairing_key TEXT NOT NULL,
  paired_at_ms INTEGER NOT NULL
);
