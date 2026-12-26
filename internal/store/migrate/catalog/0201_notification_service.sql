-- CORE-5170. Never resolve requested destinations on signup. Only an
-- administrator may turn the untrusted request into a bound grant.
CREATE TABLE notification_service (
    id TEXT PRIMARY KEY,
    credential_hash BLOB NOT NULL UNIQUE CHECK (length(credential_hash) = 32),
    name TEXT NOT NULL,
    profile_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending','approved','revoked','denied')),
    created_ms INTEGER NOT NULL,
    expires_ms INTEGER NOT NULL,
    granted_profile TEXT REFERENCES profile(id) ON DELETE CASCADE,
    granted_device TEXT REFERENCES device(id) ON DELETE CASCADE,
    CHECK (status != 'approved' OR
        (granted_profile IS profile_id AND COALESCE(granted_device, '') = device_id))
);
CREATE INDEX idx_notification_service_expiry ON notification_service(expires_ms);
