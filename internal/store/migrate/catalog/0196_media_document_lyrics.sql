-- Allow 'lyrics' documents in media_document for cached online lyrics lookups (e.g. LRCLIB).
-- SQLite cannot alter a table CHECK constraint in place, so rebuild media_document
-- preserving all columns, defaults, primary key, and WITHOUT ROWID storage.
-- Append-only past the FREEZE-4 marker (ADR-0011 §2): schemaFreezeCatalogMigrations
-- bumps 186 -> 187 in schema_freeze_catalog.go in this same commit.

CREATE TABLE media_document_new (
  media_id TEXT NOT NULL REFERENCES media(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('chapters', 'transcript', 'lyrics')),
  source_url TEXT NOT NULL CHECK (source_url <> ''),
  media_type TEXT NOT NULL DEFAULT '',
  body BLOB NOT NULL,
  fetched_at_ms INTEGER NOT NULL,
  published INTEGER NOT NULL DEFAULT 0 CHECK (published IN (0, 1)),
  PRIMARY KEY (media_id, kind)
) WITHOUT ROWID;

INSERT INTO media_document_new
  (media_id, kind, source_url, media_type, body, fetched_at_ms, published)
SELECT media_id, kind, source_url, media_type, body, fetched_at_ms, published
FROM media_document;

DROP TABLE media_document;

ALTER TABLE media_document_new RENAME TO media_document;
