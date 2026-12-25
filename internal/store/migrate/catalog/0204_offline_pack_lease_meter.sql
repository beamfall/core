-- CORE-5053: keep accounting with the exact credential so revocation,
-- expiration and backup restore clear it with the grant.
ALTER TABLE offline_pack_download_grant ADD COLUMN charged_bytes INTEGER NOT NULL DEFAULT 0 CHECK (charged_bytes >= 0);
ALTER TABLE offline_pack_download_grant ADD COLUMN delivered_ranges TEXT NOT NULL DEFAULT '[]';
ALTER TABLE offline_pack_download_grant ADD COLUMN completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1));
