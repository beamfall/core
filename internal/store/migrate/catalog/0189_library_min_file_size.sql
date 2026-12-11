-- CORE-0619: per-Library minimum file size in bytes. A scan leaves out any
-- file smaller than this, as a partial or junk download. Zero, the default,
-- means no minimum, so every existing Library keeps indexing every size.
ALTER TABLE library ADD COLUMN min_file_size INTEGER NOT NULL DEFAULT 0;
