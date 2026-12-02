-- Previously issued grants have no frozen Part binding and cannot be upgraded.
DELETE FROM offline_pack_download_grant;
ALTER TABLE offline_pack_download_grant ADD COLUMN media_id TEXT NOT NULL DEFAULT '';
ALTER TABLE offline_pack_download_grant ADD COLUMN part_ordinal INTEGER NOT NULL DEFAULT 0 CHECK (part_ordinal >= 0);
ALTER TABLE offline_pack_download_grant ADD COLUMN requires_reveal INTEGER NOT NULL DEFAULT 0 CHECK (requires_reveal IN (0, 1));
ALTER TABLE offline_pack_download_grant ADD COLUMN member_libraries_json TEXT NOT NULL DEFAULT '[]';

DROP TRIGGER offline_pack_download_grant_rebind_session;
CREATE TRIGGER offline_pack_download_grant_rebind_session
AFTER UPDATE OF profile_id, reveal_generation ON auth_session
BEGIN
  DELETE FROM offline_pack_download_grant
  WHERE session_id = NEW.id
    AND (OLD.profile_id <> NEW.profile_id
      OR substr(OLD.reveal_generation, 17) <> substr(NEW.reveal_generation, 17)
      OR (requires_reveal = 1 AND OLD.reveal_generation <> NEW.reveal_generation));
END;
