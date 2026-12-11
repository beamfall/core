-- CORE-2987: mirrors catalog 0173 in the owning Library plane: a still Media
-- paired with the Media holding its short motion file.
CREATE TABLE IF NOT EXISTS media_motion_part (
  media_id TEXT NOT NULL PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  motion_media_id TEXT NOT NULL UNIQUE REFERENCES media(id) ON DELETE CASCADE,
  pairing_key TEXT NOT NULL,
  paired_at_ms INTEGER NOT NULL
);
