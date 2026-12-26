-- CORE-5034: per-Library watch history policy. Default ON: every existing and
-- new Library keeps history until a manager turns it off.
ALTER TABLE library ADD COLUMN watch_history INTEGER NOT NULL DEFAULT 1;
