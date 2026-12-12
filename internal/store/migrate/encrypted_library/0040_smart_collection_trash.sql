-- CORE-3122: mirrors catalog 0194 for an Encrypted Library's smart Collections
-- (ADR-0045 plane, encrypted-library 0015): a deleted Smart Collection keeps
-- its row with trashed_at_ms set until it is restored. NULL means live.
ALTER TABLE smart_collection ADD COLUMN trashed_at_ms INTEGER;
