-- CORE-3619 (offline ownership C5, C6): the history token that orders an
-- owner's reports and deletions, the deletion IDs whose events step
-- committed, and the applied report event IDs per owner and Device. All three
-- live beside the history they guard, so a backup holds history and token
-- together.
CREATE TABLE history_token (
    owner_id      TEXT PRIMARY KEY NOT NULL,
    token         TEXT NOT NULL,
    tombstoned    INTEGER NOT NULL DEFAULT 0 CHECK (tombstoned IN (0, 1)),
    updated_at_ms INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE history_deletion_erased (
    operation_id  TEXT PRIMARY KEY NOT NULL,
    owner_id      TEXT NOT NULL,
    erased_at_ms  INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE history_event_ledger (
    owner_id      TEXT NOT NULL,
    device_id     TEXT NOT NULL,
    event_id      TEXT NOT NULL,
    applied_at_ms INTEGER NOT NULL,
    PRIMARY KEY (owner_id, device_id, event_id)
) WITHOUT ROWID;
