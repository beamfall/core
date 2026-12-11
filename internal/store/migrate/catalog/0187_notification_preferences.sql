-- CORE-4257: per-Profile notification preferences and watchlist arrivals.
--
-- One row per Profile and notification kind the Profile changed. A kind with
-- no row is delivered to the inbox and pushed, as before this table existed.
CREATE TABLE notification_preference (
    profile_id TEXT NOT NULL REFERENCES profile(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    inbox INTEGER NOT NULL CHECK (inbox IN (0, 1)),
    push INTEGER NOT NULL CHECK (push IN (0, 1)),
    PRIMARY KEY (profile_id, kind)
) WITHOUT ROWID;

-- A watchlisted container's ordered children as of its last arrival pass.
-- The first pass over a container only records what is already there, so
-- watchlisting something never notifies its existing Media. Seen rows are kept
-- independently of Media lifetime, so a purged and recreated Media ID does not
-- notify twice.
CREATE TABLE watchlist_arrival_container (
    container_id TEXT PRIMARY KEY,
    scanned_at_ms INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE watchlist_arrival_seen (
    container_id TEXT NOT NULL REFERENCES watchlist_arrival_container(container_id) ON DELETE CASCADE,
    media_id TEXT NOT NULL,
    PRIMARY KEY (container_id, media_id)
) WITHOUT ROWID;

CREATE INDEX notification_watchlist_media_idx ON notification(ref) WHERE kind = 'watchlist-arrival';

-- Retire an arrival when its Media is purged, so a recycled ID cannot make an
-- old notification visible again.
CREATE TRIGGER watchlist_arrival_media_deleted
AFTER DELETE ON media
BEGIN
    DELETE FROM notification WHERE kind = 'watchlist-arrival' AND ref = OLD.id;
END;
