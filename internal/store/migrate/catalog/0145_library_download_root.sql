-- CORE-3652: the direct byte route opens a cataloged file through an os.Root
-- held on a trusted root, never by walking the file's own path. A Subscription
-- downloads into its root folder, which need not be one of the Library's
-- folders, so the root it published into is recorded here. The row outlives the
-- Subscription (no reference to it): a download kept after an unsubscribe still
-- serves from the root that produced it. It leaves with its Library.
CREATE TABLE library_download_root (
  library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
  root TEXT NOT NULL CHECK (root <> ''),
  PRIMARY KEY (library_id, root)
) WITHOUT ROWID;

-- Existing Subscriptions' roots. Encrypted Libraries refuse Subscriptions, and
-- their legacy rows leave the catalog, so none of their paths is copied here.
-- Downloads of a Subscription removed before this migration have no recorded
-- root and the direct route refuses them (404) unless a Library folder holds
-- them.
INSERT OR IGNORE INTO library_download_root(library_id, root)
SELECT subscription.library_id, subscription.root
FROM subscription JOIN library ON library.id = subscription.library_id
WHERE library.encrypted = 0 AND subscription.root <> '';
