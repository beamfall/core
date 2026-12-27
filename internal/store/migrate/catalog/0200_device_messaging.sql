-- CORE-5170. Existing inbox entries remain profile-wide and never expire.
ALTER TABLE notification ADD COLUMN target_device_id TEXT NOT NULL DEFAULT '';
ALTER TABLE notification ADD COLUMN expires_at_ms INTEGER;
ALTER TABLE notification ADD COLUMN sender TEXT NOT NULL DEFAULT '';
ALTER TABLE notification ADD COLUMN send_key TEXT NOT NULL DEFAULT '';
ALTER TABLE notification ADD COLUMN send_digest BLOB;
CREATE UNIQUE INDEX notification_sent ON notification(sender, recipient_profile_id, send_key) WHERE sender <> '';
CREATE INDEX notification_rate ON notification(sender, created_at_ms) WHERE sender <> '';
CREATE INDEX notification_expiry ON notification(expires_at_ms) WHERE expires_at_ms IS NOT NULL;

-- No token is copied here. Resolve current registrations at delivery time.
CREATE TABLE notification_push_work (
    notification_id TEXT NOT NULL REFERENCES notification(id) ON DELETE CASCADE,
    device_id TEXT NOT NULL REFERENCES device(id) ON DELETE CASCADE,
    due_ms INTEGER NOT NULL,
    attempt INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(notification_id, device_id)
) WITHOUT ROWID;
CREATE INDEX notification_push_due ON notification_push_work(due_ms);
