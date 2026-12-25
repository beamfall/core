-- CORE-5153: per-Library opt-in to follow symlinked folders whose resolved
-- targets lie outside the resolved Library root. Default OFF.
ALTER TABLE library ADD COLUMN follow_external_symlinks INTEGER NOT NULL DEFAULT 0;
