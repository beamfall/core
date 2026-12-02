-- CORE-2965: older pollers recorded the URL before writing derived data.
-- Keep those document bodies readable and let ingest retry their publication.
ALTER TABLE media_document ADD COLUMN published INTEGER NOT NULL DEFAULT 0 CHECK (published IN (0, 1));
