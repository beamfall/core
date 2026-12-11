-- The parent row key an operator chose with a manual ordinal (CORE-3814):
-- the release a track was assigned on, so later lookups keep it. Empty when
-- the ordinal names no parent.
ALTER TABLE media_operator_ordinal ADD COLUMN parent_key TEXT NOT NULL DEFAULT '' CHECK (length(parent_key) <= 128);
