-- CORE-2794: a replay must use the Library that originally queued the action.
ALTER TABLE media_artwork_action ADD COLUMN owner_library_id TEXT NOT NULL DEFAULT '';
UPDATE media_artwork_action SET state = 'superseded' WHERE state = 'pending';
-- A journaled artwork file is completed only for the publication the catalog committed.
ALTER TABLE artwork_candidate ADD COLUMN publication_id TEXT NOT NULL DEFAULT '';
-- A revert journal is replayed only for the revert this identity committed.
CREATE TABLE artwork_revert (
  media_id TEXT NOT NULL,
  slot TEXT NOT NULL,
  revert_id TEXT NOT NULL,
  PRIMARY KEY (media_id, slot)
);
