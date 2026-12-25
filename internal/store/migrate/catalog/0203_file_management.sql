-- ADR-0258: per-library file management policy, non-Media path-item undo
-- journal arm, and anti-loop tag-writeback tracking on media_file.
CREATE TABLE IF NOT EXISTS library_file_policy (
  library_id TEXT PRIMARY KEY REFERENCES library(id) ON DELETE CASCADE,
  policy_json TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS op_batch_path_item (
  batch_id TEXT NOT NULL REFERENCES op_batch(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL,
  op TEXT NOT NULL,
  source_path TEXT NOT NULL,
  target_path TEXT NOT NULL,
  prior_state TEXT NOT NULL,
  PRIMARY KEY (batch_id, seq)
);

CREATE INDEX IF NOT EXISTS op_batch_path_item_batch_idx ON op_batch_path_item(batch_id);

ALTER TABLE media_file ADD COLUMN last_tag_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE media_file ADD COLUMN last_tag_sync_ms INTEGER NOT NULL DEFAULT 0;
