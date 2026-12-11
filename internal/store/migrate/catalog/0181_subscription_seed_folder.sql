-- CORE-2964: seeding a Library's existing feed downloads. A Manager points the
-- seed job at a folder inside a Library root; the job matches each subfolder's
-- files to a feed and records the outcome here, one row per folder. Folders
-- that matched well enough are 'accepted' and name the Subscription they were
-- associated with; the rest wait as 'pending' review items until a Manager
-- accepts or skips them. A rerun leaves accepted and skipped folders as they
-- are. Files are never moved or deleted. proposed_feed_url is secret class
-- (it may come from a file tag) and is never logged. Encrypted Libraries are
-- refused before any row is written. Read only by the seed job and its
-- review list, off the entity-query hot path.
CREATE TABLE subscription_seed_folder (
  library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
  folder TEXT NOT NULL CHECK (folder <> ''),
  state TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'skipped')),
  proposed_feed_url TEXT NOT NULL DEFAULT '',
  proposed_title TEXT NOT NULL DEFAULT '',
  subscription_id TEXT NOT NULL DEFAULT '',
  file_count INTEGER NOT NULL DEFAULT 0,
  strong_count INTEGER NOT NULL DEFAULT 0,
  matched_count INTEGER NOT NULL DEFAULT 0,
  duplicate_count INTEGER NOT NULL DEFAULT 0,
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (library_id, folder)
) WITHOUT ROWID;
