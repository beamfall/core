-- CORE-3671: the public links a feed publishes, kept for share links. link_url
-- on subscription is the channel website; on subscription_entry it is the
-- item's own link. Ingest stores only a credential-free public URL, so a
-- credentialed link is never written here; reads sanitise again.
ALTER TABLE subscription ADD COLUMN link_url TEXT NOT NULL DEFAULT '' CHECK (length(link_url) <= 2048);
ALTER TABLE subscription_entry ADD COLUMN link_url TEXT NOT NULL DEFAULT '' CHECK (length(link_url) <= 2048);
