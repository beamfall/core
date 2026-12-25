-- Append-only past the FREEZE-4 marker (ADR-0011 §2): schemaFreezeCatalogMigrations
-- bumps 194 -> 195 in schema_freeze_catalog.go in this same commit.
--
-- Skip no-op FTS5 delete+insert rewrites when an UPDATE on media touches
-- title (e.g. ON CONFLICT DO UPDATE) without changing its value.

DROP TRIGGER IF EXISTS media_fts_update;

CREATE TRIGGER media_fts_update AFTER UPDATE OF title ON media
WHEN old.title <> new.title
BEGIN
  INSERT INTO media_fts(media_fts, rowid, title) VALUES ('delete', old.rowid, old.title);
  INSERT INTO media_fts(rowid, title) VALUES (new.rowid, new.title);
END;
