-- Mirrors catalog 0185 (CORE-0701) in the owning Library plane.
-- CORE-0701: the file-system identity a scan last saw for each file: device,
-- inode and ctime (nanoseconds), stored as the raw 64-bit values. Zero means
-- not recorded (rows from before this migration, or a platform without inode
-- numbers); the scan then falls back to size and mtime. A same-path scan
-- reuses a row only when the recorded identity still matches, and a file
-- found at a new path whose device and inode match a row whose old path is
-- gone relinks that row instead of being added as new Media.
ALTER TABLE media_file ADD COLUMN stat_device INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_file ADD COLUMN stat_inode INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_file ADD COLUMN stat_ctime_ns INTEGER NOT NULL DEFAULT 0;
CREATE INDEX media_file_stat_identity_idx ON media_file(stat_device, stat_inode)
  WHERE stat_inode <> 0;
