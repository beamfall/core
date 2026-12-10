-- Per-Media orientation override (CORE-2991, photos design §5.2). A manager
-- rotates a photo without touching the original file: quarter_turns is the
-- extra clockwise rotation applied after the file's own EXIF orientation when
-- previews and thumbnails are derived. The row lives apart from Media fields
-- so a rescan, which rewrites scanned fields, never drops it. A row of 0 is
-- never kept.
CREATE TABLE IF NOT EXISTS media_orientation_override (
  media_id TEXT PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  quarter_turns INTEGER NOT NULL CHECK (quarter_turns BETWEEN 1 AND 3),
  updated_at_ms INTEGER NOT NULL
);
