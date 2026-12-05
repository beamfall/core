-- ADR-0011: mirror the catalog's covering, Library-scoped operator Entity
-- picker index in each encrypted plane.
CREATE INDEX entity_library_kind_live_title_idx ON entity(library_id, kind, title COLLATE NOCASE, id)
WHERE trashed_at_ms IS NULL;
