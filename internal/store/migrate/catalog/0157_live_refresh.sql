-- CORE-3773 (ADR-0244): the guide refresh outcome per live Library, surfaced
-- on Library health. failure holds a stable code, never provider text, so no
-- origin address can reach a client through it.
CREATE TABLE live_refresh (
  library_id TEXT NOT NULL PRIMARY KEY REFERENCES library(id) ON DELETE CASCADE,
  attempted_at_ms INTEGER NOT NULL,
  succeeded_at_ms INTEGER,
  failure TEXT NOT NULL DEFAULT '',
  consecutive_failures INTEGER NOT NULL DEFAULT 0
);
