-- CORE-3164: Stage queue work before restoring the catalog. Recovery consumes
-- the plan and updates the queue together once the catalog restore is durable.
CREATE TABLE version_merge_undo (
    batch_id TEXT PRIMARY KEY NOT NULL,
    payload TEXT NOT NULL
);
