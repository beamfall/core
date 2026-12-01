-- CORE-2991: the non-destructive rotate of a still image, a per-Media
-- orientation override applied on top of the source's own EXIF orientation
-- when previews and thumbnails are derived. The original file is never
-- touched, and a rescan leaves the row alone. No row means no override.
-- Mirrors catalog 0161 in the owning Library plane.
CREATE TABLE media_rotation (
  media_id TEXT NOT NULL PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
  degrees INTEGER NOT NULL CHECK (degrees IN (90, 180, 270))
);
