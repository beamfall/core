-- CORE-4184: each background job kind's slot state from the resource
-- governor, one row per kind, so the waiting order and yield counts survive a
-- restart. holding is the slots the kind held at the last save; a new process
-- reaps those rather than restoring them. waiting_since_ms is 0 when the kind
-- was not waiting. The governor rewrites the whole table on change, off the
-- entity-query hot path.
CREATE TABLE governor_kind_state (
  kind TEXT PRIMARY KEY CHECK (kind <> ''),
  holding INTEGER NOT NULL DEFAULT 0 CHECK (holding >= 0),
  waiting_since_ms INTEGER NOT NULL DEFAULT 0 CHECK (waiting_since_ms >= 0),
  yields INTEGER NOT NULL DEFAULT 0 CHECK (yields >= 0),
  updated_at_ms INTEGER NOT NULL
);
