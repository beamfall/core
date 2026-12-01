-- CORE-2991: mirrors catalog 0159 in the owning Library plane: the clockwise
-- rotation a user applied to an image Media, applied at derivation time.
ALTER TABLE media ADD COLUMN orientation_override INTEGER NOT NULL DEFAULT 0
  CHECK (orientation_override IN (0, 90, 180, 270));
