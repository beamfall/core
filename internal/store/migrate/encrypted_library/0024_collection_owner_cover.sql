-- CORE-2992: mirrors catalog 0158 in the owning Library plane: the private
-- owner Profile and chosen cover Media of a static Collection.
ALTER TABLE collection ADD COLUMN owner_profile_id TEXT;
ALTER TABLE collection ADD COLUMN cover_media_id TEXT;

CREATE INDEX IF NOT EXISTS collection_library_owner_idx
  ON collection(library_id, owner_profile_id, trashed_at_ms);
