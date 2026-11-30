-- CORE-2794: a replay must use the Library that originally queued the action.
ALTER TABLE media_artwork_action ADD COLUMN owner_library_id TEXT NOT NULL DEFAULT '';
UPDATE media_artwork_action SET state = 'superseded' WHERE state = 'pending';
