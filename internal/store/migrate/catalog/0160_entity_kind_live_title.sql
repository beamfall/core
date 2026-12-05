-- ADR-0011: use a covering, Library-scoped prefix index for the operator
-- Entity picker. library_id leads so a visible-Library lookup never walks
-- matching titles from a restricted Library before applying Reveal.
CREATE INDEX entity_library_kind_live_title_idx ON entity(library_id, kind, title COLLATE NOCASE, id)
WHERE trashed_at_ms IS NULL;
