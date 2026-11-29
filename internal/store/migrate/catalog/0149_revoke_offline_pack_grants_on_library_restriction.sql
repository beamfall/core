-- Existing grants predate durable restriction invalidation. Their issue-time
-- classification cannot prove that no member changed restriction since issue.
DELETE FROM offline_pack_download_grant;

CREATE TRIGGER offline_pack_download_grant_restrict_library
AFTER UPDATE OF is_restricted ON library
WHEN OLD.is_restricted = 0 AND NEW.is_restricted = 1
BEGIN
  DELETE FROM offline_pack_download_grant
  WHERE NEW.id IN (SELECT value FROM json_each(member_libraries_json));
END;
