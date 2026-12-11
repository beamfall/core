-- CORE-3511: shared-catalog half of the identification erasure and artwork
-- retry changes. The Encrypted Library mirror is encrypted-library 0031.
-- Identification revisions stay immutable except for one erasure: a Profile
-- deletion clears the deleted Profile from actor_profile_id, and nothing else
-- in the row may change in that same UPDATE.
DROP TRIGGER media_identification_revision_immutable;
CREATE TRIGGER media_identification_revision_immutable
BEFORE UPDATE ON media_identification_revision
WHEN NOT (
  NEW.actor_profile_id IS NULL
  AND NEW.media_id IS OLD.media_id
  AND NEW.revision IS OLD.revision
  AND NEW.request_id IS OLD.request_id
  AND NEW.request_digest IS OLD.request_digest
  AND NEW.kind IS OLD.kind
  AND NEW.plugin_id IS OLD.plugin_id
  AND NEW.scraper_id IS OLD.scraper_id
  AND NEW.candidate_id IS OLD.candidate_id
  AND NEW.detail_json IS OLD.detail_json
  AND NEW.applied_at_ms IS OLD.applied_at_ms
)
BEGIN
  SELECT RAISE(ABORT, 'identification revisions are immutable');
END;
-- A failed artwork fetch stays pending and is retried with backoff: attempts
-- counts failed fetches and next_attempt_at_ms is when the action is next due.
-- After the last allowed attempt the action completes with its failure outcome.
ALTER TABLE media_artwork_action ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0);
ALTER TABLE media_artwork_action ADD COLUMN next_attempt_at_ms INTEGER NOT NULL DEFAULT 0;
CREATE INDEX media_artwork_action_due ON media_artwork_action(next_attempt_at_ms, created_at_ms) WHERE state = 'pending';
