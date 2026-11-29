-- CORE-3736: one-use ciphertext download credentials.
CREATE TABLE offline_pack_download_grant (
  secret_hash   BLOB NOT NULL PRIMARY KEY CHECK (length(secret_hash) = 32),
  pack_id       TEXT NOT NULL REFERENCES offline_pack(id) ON DELETE CASCADE,
  session_id    TEXT NOT NULL REFERENCES auth_session(id) ON DELETE CASCADE,
  expires_at_ms INTEGER NOT NULL
);
CREATE INDEX offline_pack_download_grant_pack ON offline_pack_download_grant(pack_id);
CREATE INDEX offline_pack_download_grant_session ON offline_pack_download_grant(session_id);
CREATE INDEX offline_pack_download_grant_expiry ON offline_pack_download_grant(expires_at_ms);

-- Invalidate on revocation even if the same Profile, Device or Session is
-- later restored to its old settings.
CREATE TRIGGER offline_pack_download_grant_revoke_device
AFTER UPDATE OF revoked ON device
WHEN NEW.revoked = 1
BEGIN
  DELETE FROM offline_pack_download_grant
  WHERE session_id IN (SELECT id FROM auth_session WHERE device_id = NEW.id);
END;

CREATE TRIGGER offline_pack_download_grant_disable_profile
AFTER UPDATE OF disabled ON profile
WHEN NEW.disabled = 1
BEGIN
  DELETE FROM offline_pack_download_grant
  WHERE session_id IN (SELECT id FROM auth_session WHERE profile_id = NEW.id);
END;

CREATE TRIGGER offline_pack_download_grant_rebind_session
AFTER UPDATE OF profile_id, reveal_generation ON auth_session
WHEN OLD.profile_id <> NEW.profile_id OR OLD.reveal_generation <> NEW.reveal_generation
BEGIN
  DELETE FROM offline_pack_download_grant WHERE session_id = NEW.id;
END;

CREATE TRIGGER offline_pack_download_grant_change_pack
AFTER UPDATE OF state, profile_id, device_enrollment_id, device_attested, manifest_revision, manifest_sha256,
  rev_grant, rev_enrollment, rev_profile, rev_library_policy, rev_backup ON offline_pack
BEGIN
  DELETE FROM offline_pack_download_grant WHERE pack_id = NEW.id;
END;
