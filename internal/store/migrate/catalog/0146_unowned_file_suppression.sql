-- Preserve older unowned suppressions for matching. A new owned suppression
-- of the same fingerprint has independent provenance and reset semantics.
CREATE TABLE unmatched_suppression_next (
    scope TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    record_id TEXT,
    source_handle TEXT NOT NULL DEFAULT '',
    actor_profile_id TEXT,
    created_at_ms INTEGER NOT NULL
);

INSERT INTO unmatched_suppression_next (scope, scope_key, record_id, source_handle, actor_profile_id, created_at_ms)
SELECT scope, scope_key, record_id, source_handle, actor_profile_id, created_at_ms
FROM unmatched_suppression;

DROP TABLE unmatched_suppression;
ALTER TABLE unmatched_suppression_next RENAME TO unmatched_suppression;

CREATE UNIQUE INDEX unmatched_suppression_identity_idx
    ON unmatched_suppression (scope, scope_key, (record_id IS NULL));
CREATE INDEX unmatched_suppression_record_idx ON unmatched_suppression (record_id);
