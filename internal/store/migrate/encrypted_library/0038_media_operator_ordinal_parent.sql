-- Mirror catalog 0192: the parent row key of a manual ordinal (CORE-3814).
ALTER TABLE media_operator_ordinal ADD COLUMN parent_key TEXT NOT NULL DEFAULT '' CHECK (length(parent_key) <= 128);
