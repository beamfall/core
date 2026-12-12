-- CORE-3122: deleting a Smart Collection moves it to server-side trash
-- (AGENTS.md invariant 5) instead of removing the row, so it can be restored
-- with its name, Source and sort expressions intact. NULL means live; every
-- user-facing read filters trashed rows out.
ALTER TABLE smart_collection ADD COLUMN trashed_at_ms INTEGER;
