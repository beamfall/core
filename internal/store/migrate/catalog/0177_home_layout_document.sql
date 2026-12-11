-- CORE-4190 (ADR-0251 §3.2, §3.7, §3.9): Home layout v2 storage. One layout
-- document per (scope, scope_id) stores a delta over the layer above; every
-- save, reset and restore writes a revision row (the 20 most recent are kept);
-- a lock record beside a template or Profile document limits Profile edits.
-- The library_* scopes are reserved for Library landing pages (CORE-4200).
-- Revision, base revision, actor and time are columns, not part of
-- document_json, so a Profile erasure can clear an actor in place.
-- The store converts every home_config row and every nav_override Profile
-- Home preference into a revision-1 document in the same transaction as this
-- migration (store.convertHomeLayoutsV1Tx). home_config and nav_override stay
-- readable for one release for rollback.
CREATE TABLE home_layout_document (
  scope         TEXT    NOT NULL CHECK (scope IN ('server_template', 'profile', 'library_template', 'library_profile')),
  scope_id      TEXT    NOT NULL DEFAULT '',
  revision      INTEGER NOT NULL CHECK (revision > 0),
  document_json TEXT    NOT NULL,
  actor         TEXT    NOT NULL DEFAULT '',
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (scope, scope_id)
);

-- document_json is NULL for a revision that leaves no document (a reset).
CREATE TABLE home_layout_revision (
  scope         TEXT    NOT NULL CHECK (scope IN ('server_template', 'profile', 'library_template', 'library_profile')),
  scope_id      TEXT    NOT NULL DEFAULT '',
  revision      INTEGER NOT NULL CHECK (revision > 0),
  base_revision INTEGER NOT NULL CHECK (base_revision >= 0 AND base_revision < revision),
  kind          TEXT    NOT NULL CHECK (kind IN ('save', 'reset', 'restore', 'migrate')),
  restored_from INTEGER CHECK (restored_from IS NULL OR (kind = 'restore' AND restored_from > 0)),
  document_json TEXT,
  actor         TEXT    NOT NULL DEFAULT '',
  saved_at_ms   INTEGER NOT NULL,
  PRIMARY KEY (scope, scope_id, revision)
);

CREATE TABLE home_layout_lock (
  scope            TEXT    NOT NULL CHECK (scope IN ('server_template', 'profile', 'library_template', 'library_profile')),
  scope_id         TEXT    NOT NULL DEFAULT '',
  mode             TEXT    NOT NULL CHECK (mode IN ('none', 'rows', 'all')),
  locked_rows_json TEXT    NOT NULL DEFAULT '[]',
  actor            TEXT    NOT NULL DEFAULT '',
  at_ms            INTEGER NOT NULL,
  PRIMARY KEY (scope, scope_id)
);
