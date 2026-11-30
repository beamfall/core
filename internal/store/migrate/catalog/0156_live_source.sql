-- CORE-3772 (ADR-0244): a Live Source is a file-less Media flagged live. Core keeps
-- only the plugin's opaque locator, never an origin URL or credential.
ALTER TABLE media ADD COLUMN live INTEGER NOT NULL DEFAULT 0;
-- One row per live Library: the schedule window its last ingest covered.
CREATE TABLE live_lineup (
  library_id TEXT NOT NULL PRIMARY KEY REFERENCES library(id) ON DELETE CASCADE,
  window_from_ms INTEGER NOT NULL,
  window_to_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL
);
CREATE TABLE live_source (
  media_id TEXT NOT NULL PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
  source_key TEXT NOT NULL,
  locator TEXT NOT NULL,
  display_number TEXT NOT NULL DEFAULT '',
  artwork_ref TEXT NOT NULL DEFAULT '',
  max_tunes INTEGER NOT NULL DEFAULT 0,
  position INTEGER NOT NULL DEFAULT 0,
  -- The trash stamp of the ingest that trashed this Live Source for leaving the
  -- lineup. A return to the lineup restores it only while its Media still
  -- carries that stamp, so an item someone trashed stays in trash.
  departed_at_ms INTEGER,
  UNIQUE (library_id, source_key)
);
-- Schedule Slots are guide rows, not Media.
CREATE TABLE schedule_slot (
  media_id TEXT NOT NULL REFERENCES live_source(media_id) ON DELETE CASCADE,
  library_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL,
  end_ms INTEGER NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  subtitle TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  tags_json TEXT NOT NULL DEFAULT '[]',
  artwork_ref TEXT NOT NULL DEFAULT '',
  rating TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (media_id, start_ms)
);
CREATE INDEX schedule_slot_library_start ON schedule_slot(library_id, start_ms);
CREATE INDEX schedule_slot_end ON schedule_slot(end_ms);
