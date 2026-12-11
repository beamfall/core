-- Mirror catalog 0193: the channel website and item links (CORE-3671).
ALTER TABLE subscription ADD COLUMN link_url TEXT NOT NULL DEFAULT '' CHECK (length(link_url) <= 2048);
ALTER TABLE subscription_entry ADD COLUMN link_url TEXT NOT NULL DEFAULT '' CHECK (length(link_url) <= 2048);
