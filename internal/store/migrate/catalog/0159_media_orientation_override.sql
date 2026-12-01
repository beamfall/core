-- CORE-2991: non-destructive rotate. orientation_override is the clockwise
-- quarter-turn rotation (0, 90, 180 or 270 degrees) a user applied to an image
-- Media, on top of the file's own EXIF orientation. Preview and thumbnail
-- derivation apply it; the original file is never rewritten. A scan never
-- writes the column, so a rescan keeps the override.
ALTER TABLE media ADD COLUMN orientation_override INTEGER NOT NULL DEFAULT 0
  CHECK (orientation_override IN (0, 90, 180, 270));
