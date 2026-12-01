-- CORE-3804: mirrors catalog 0162 in the owning Library plane, so the Hidden
-- predicate on plane Media reads a table in the same database.
CREATE TABLE IF NOT EXISTS media_hidden (
  media_id TEXT PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  profile_id TEXT NOT NULL,
  hidden_at_ms INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS media_hidden_profile_idx
  ON media_hidden(profile_id, hidden_at_ms DESC);
