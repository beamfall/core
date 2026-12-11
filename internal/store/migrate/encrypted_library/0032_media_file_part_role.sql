-- CORE-4203 (ADR-0045 amendment A.1): mirrors catalog 0176 so both catalog
-- planes carry the same Part role and the one-live-motion-Part index.
ALTER TABLE media_file ADD COLUMN part_role TEXT NOT NULL DEFAULT '' CHECK (part_role IN ('', 'motion'));
CREATE UNIQUE INDEX media_file_available_motion_part_uq
  ON media_file(media_id, version_label)
  WHERE missing_at_ms IS NULL AND part_role = 'motion';
