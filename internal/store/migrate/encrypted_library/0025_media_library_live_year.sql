-- ADR-0011: skip entity-card year lookups in Libraries without dated Media.
CREATE INDEX media_library_live_year_idx ON media(library_id)
WHERE year > 0 AND trashed_at_ms IS NULL;
