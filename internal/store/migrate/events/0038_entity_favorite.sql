-- CORE-3322 — per-Profile favourites for Entities (albums, artists).
--
-- media_favorite keys Media only and doubles as the retention keep bit, so an
-- Entity favourite gets its own table instead of a target kind there. Rows are
-- deleted with the Profile, pruned when the Entity leaves the catalog and
-- carried by a title-fold merge.
CREATE TABLE entity_favorite (
  profile_id TEXT NOT NULL,
  entity_id TEXT NOT NULL,
  favorited_at_ms INTEGER NOT NULL,
  PRIMARY KEY (profile_id, entity_id)
);

CREATE INDEX entity_favorite_recent ON entity_favorite(profile_id, favorited_at_ms DESC);
