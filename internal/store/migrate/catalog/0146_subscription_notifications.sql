-- CORE-3667: default-off Profile settings for Subscription notifications.
CREATE TABLE subscription_notification_settings (
    profile_id TEXT PRIMARY KEY REFERENCES profile(id) ON DELETE CASCADE,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    quiet_start TEXT NOT NULL DEFAULT '',
    quiet_end TEXT NOT NULL DEFAULT '',
    time_zone TEXT NOT NULL DEFAULT ''
);

ALTER TABLE notification ADD COLUMN media_count INTEGER NOT NULL DEFAULT 0;

-- Keep the first observation independently of Media lifetime. Purging a Media
-- row cascades to subscription_entry and must never rearm its notification.
CREATE TABLE subscription_notification_seen (
    subscription_id TEXT NOT NULL REFERENCES subscription(id) ON DELETE CASCADE,
    media_id TEXT NOT NULL,
    PRIMARY KEY (subscription_id, media_id)
) WITHOUT ROWID;

INSERT OR IGNORE INTO subscription_notification_seen (subscription_id, media_id)
SELECT subscription_id, media_id FROM subscription_entry;

-- A feed can recreate a purged Media ID. Retire that old event at deletion
-- so the recycled ID cannot make an old notification visible again.
CREATE INDEX notification_subscription_media_idx ON notification(ref) WHERE kind = 'subscription-new';

CREATE TRIGGER subscription_notification_media_deleted
AFTER DELETE ON media
BEGIN
    DELETE FROM notification WHERE kind = 'subscription-new' AND ref = OLD.id;
END;
