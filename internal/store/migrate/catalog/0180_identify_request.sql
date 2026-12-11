-- CORE-1205: provider identification runs as its own background job, not
-- inside the scan. The scan records what it would have identified, one row per
-- Media, and returns; the Library's identify job works the rows off oldest
-- first and deletes each one it finishes. A rescan that records the same Media
-- again replaces the row, so the newer parse wins. Rows survive a restart,
-- which is how identification resumes. Read only by the identify job, off the
-- entity-query hot path. Encrypted Libraries keep identifying inline and never
-- write here.
CREATE TABLE identify_request (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  media_id TEXT NOT NULL UNIQUE REFERENCES media(id) ON DELETE CASCADE,
  plugin_id TEXT NOT NULL CHECK (plugin_id <> ''),
  fingerprint TEXT NOT NULL DEFAULT '',
  parsed TEXT NOT NULL CHECK (json_valid(parsed)),
  queued_at_ms INTEGER NOT NULL
);
