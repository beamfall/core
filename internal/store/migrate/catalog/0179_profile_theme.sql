-- CORE-1178 (ADR-0231 D6): custom theme documents roam with the Profile, and
-- the owner sets one server default theme. Core stores documents as authored,
-- never resolved output; every write is checked by the Go port of the theme
-- resolver (internal/theme) before it lands. The Profile's active choice is
-- the theme.selected client preference (profile_client_prefs), which names a
-- row here. Neither table is read on the entity-query hot path.
CREATE TABLE profile_theme (
  theme_id TEXT PRIMARY KEY CHECK (theme_id <> ''),
  profile_id TEXT NOT NULL REFERENCES profile(id) ON DELETE CASCADE,
  document TEXT NOT NULL CHECK (json_valid(document) AND length(document) <= 8192),
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL
);

CREATE INDEX profile_theme_profile ON profile_theme(profile_id, created_at_ms);

-- At most one row: the owner's server default theme (D5 layer 2).
CREATE TABLE server_theme_default (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  document TEXT NOT NULL CHECK (json_valid(document) AND length(document) <= 8192),
  updated_at_ms INTEGER NOT NULL
);
