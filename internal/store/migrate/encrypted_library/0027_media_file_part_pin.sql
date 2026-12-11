-- CORE-3137 (ADR-0068 amendment H): mirrors catalog 0166 so the shared import
-- path reads the same Part pin on both catalog planes.
ALTER TABLE media_file ADD COLUMN part_pinned INTEGER NOT NULL DEFAULT 0;
