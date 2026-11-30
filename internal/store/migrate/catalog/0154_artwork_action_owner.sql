-- CORE-2794: a replay must use the Library that originally queued the action.
ALTER TABLE media_artwork_action ADD COLUMN owner_library_id TEXT NOT NULL DEFAULT '';
UPDATE media_artwork_action SET state = 'superseded' WHERE state = 'pending';
-- A journaled artwork file is completed only for the publication the catalog committed.
ALTER TABLE artwork_candidate ADD COLUMN publication_id TEXT NOT NULL DEFAULT '';
