-- CORE-3804: per-Profile Hidden Media inside a shared Library. A row hides one
-- Media from every Profile but its owner, and from its owner until that
-- session Reveals. One owner per Media: a second Profile cannot hide what it
-- can no longer see. The row cascades with its Media; no Profile foreign key,
-- so a removed Profile leaves its Hidden Media hidden from everyone rather
-- than exposing them to the household.
CREATE TABLE IF NOT EXISTS media_hidden (
  media_id TEXT PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  profile_id TEXT NOT NULL,
  hidden_at_ms INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS media_hidden_profile_idx
  ON media_hidden(profile_id, hidden_at_ms DESC);
