-- CORE-4203 (ADR-0045 amendment A.1): a Part's role in its Version. '' is a
-- primary or sequential-timeline Part (every existing row); 'motion' is a short
-- companion clip paired with the still at part_ordinal 0. A motion Part sits
-- at part_ordinal 1 and is never part of the sequential timeline. At most one
-- live motion Part exists per (media_id, version_label). The Encrypted Library
-- mirror is encrypted-library 0032.
ALTER TABLE media_file ADD COLUMN part_role TEXT NOT NULL DEFAULT '' CHECK (part_role IN ('', 'motion'));
CREATE UNIQUE INDEX media_file_available_motion_part_uq
  ON media_file(media_id, version_label)
  WHERE missing_at_ms IS NULL AND part_role = 'motion';
