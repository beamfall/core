-- CORE-2992: Profile-private Collections and a chosen cover. owner_profile_id
-- NULL is the household Collection every Profile sees (CORE-1684); a value
-- makes the Collection private to that Profile, and every filtered read hides
-- it from any other viewer. No foreign key: a removed Profile leaves its
-- private Collections invisible to everyone rather than turning them into
-- household ones. cover_media_id names one member Media; reads filter it by
-- the viewer's visibility like any member.
ALTER TABLE collection ADD COLUMN owner_profile_id TEXT;
ALTER TABLE collection ADD COLUMN cover_media_id TEXT;

CREATE INDEX IF NOT EXISTS collection_library_owner_idx
  ON collection(library_id, owner_profile_id, trashed_at_ms);
