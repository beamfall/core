-- CORE-3811: Encrypted Library Subscriptions live on the Library's plane.
-- The CORE-0706 holding tables become the live Subscription tables, so they
-- gain the constraints catalog.db enforces with foreign keys and a unique
-- index: one Subscription per (Library, feed URL), and an unsubscribe that
-- removes every receipt, catalogue entry, collision and import row with it.
CREATE UNIQUE INDEX IF NOT EXISTS subscription_library_feed
  ON subscription(library_id, feed_url);

CREATE INDEX IF NOT EXISTS subscription_entry_media_idx
  ON subscription_entry(media_id);
CREATE INDEX IF NOT EXISTS subscription_entry_download_path_idx
  ON subscription_entry(download_path);

-- Adaptive poll state. catalog.db keeps it in server_config, which the plane
-- does not have; the JSON value has the same shape.
CREATE TABLE IF NOT EXISTS subscription_poll_state (
  subscription_id TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
);

CREATE TRIGGER IF NOT EXISTS subscription_plane_cascade
AFTER DELETE ON subscription
BEGIN
  DELETE FROM subscription_seen_entry WHERE subscription_id = OLD.id;
  DELETE FROM subscription_entry WHERE subscription_id = OLD.id;
  DELETE FROM subscription_entry_collision WHERE subscription_id = OLD.id;
  DELETE FROM item_state_import WHERE subscription_id = OLD.id;
  DELETE FROM subscription_poll_state WHERE subscription_id = OLD.id;
END;
