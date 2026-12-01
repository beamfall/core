-- CORE-3137 (ADR-0068 amendment H): an operator Part edit (combine, split or
-- reorder) pins each affected file's Media, Version and Part position so a
-- rescan refreshes the file's facts but never regroups or reorders it.
ALTER TABLE media_file ADD COLUMN part_pinned INTEGER NOT NULL DEFAULT 0;
