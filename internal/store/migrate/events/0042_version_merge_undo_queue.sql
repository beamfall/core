-- CORE-3752: the queue moves of a Version merge undo, persisted in the events
-- transaction that carries them and before the catalog restore commits. Owner
-- recovery reads the catalog batch: an undone batch completed, so the rows are
-- dropped; a batch still pending means the restore never committed, so the
-- moves are reversed and the rows dropped. Keyed by Profile so erasure can
-- remove a Profile's pending moves. Ordinal 0041 is taken by CORE-4450.
CREATE TABLE version_merge_undo_queue (
    batch_id TEXT NOT NULL,
    profile_id TEXT NOT NULL,
    entry_id TEXT NOT NULL DEFAULT '',
    added_at_ms INTEGER NOT NULL,
    from_media_id TEXT NOT NULL,
    to_media_id TEXT NOT NULL
);

CREATE INDEX idx_version_merge_undo_queue_batch ON version_merge_undo_queue(batch_id);
CREATE INDEX idx_version_merge_undo_queue_profile ON version_merge_undo_queue(profile_id);
