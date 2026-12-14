-- Mirror catalog 0024: keep title-sorted media browse and all-items shelves
-- on a partial index instead of sorting the visible set on every page.
CREATE INDEX IF NOT EXISTS media_library_title_nocase_idx
ON media(library_id, title COLLATE NOCASE, id)
WHERE trashed_at_ms IS NULL;
