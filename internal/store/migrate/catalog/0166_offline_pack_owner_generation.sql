-- CORE-3620 (offline ownership C3): pack rows and pending builds record the
-- owner ID and the client's create key, and each owner carries one random pack
-- generation. A deletion that removes the owner's pack rows replaces the
-- generation in the same transaction; a build records the generation it was
-- admitted under and seals nothing once that generation is no longer current.
ALTER TABLE offline_pack ADD COLUMN owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE offline_pack ADD COLUMN client_key TEXT NOT NULL DEFAULT '';
UPDATE offline_pack SET owner_id = COALESCE((SELECT p.owner_id FROM profile p WHERE p.id = offline_pack.profile_id), '');

ALTER TABLE offline_pack_build ADD COLUMN owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE offline_pack_build ADD COLUMN client_key TEXT NOT NULL DEFAULT '';
ALTER TABLE offline_pack_build ADD COLUMN pack_generation TEXT NOT NULL DEFAULT '';

CREATE TABLE offline_pack_owner_generation (
  owner_id TEXT NOT NULL PRIMARY KEY,
  generation TEXT NOT NULL
);
INSERT INTO offline_pack_owner_generation (owner_id, generation)
SELECT owner_id, 'pg-' || lower(hex(randomblob(16))) FROM profile WHERE owner_id <> '';

UPDATE offline_pack_build SET
  owner_id = COALESCE((SELECT p.owner_id FROM profile p WHERE p.id = offline_pack_build.profile_id), ''),
  pack_generation = COALESCE((SELECT g.generation FROM profile p
      JOIN offline_pack_owner_generation g ON g.owner_id = p.owner_id
      WHERE p.id = offline_pack_build.profile_id), '');

CREATE INDEX offline_pack_build_client_key ON offline_pack_build(profile_id, device_id, client_key)
  WHERE client_key <> '';

-- A deleted Profile's owner has no generation, so no build admitted under it
-- can seal afterwards and no create can name it.
CREATE TRIGGER offline_pack_owner_generation_profile_delete
AFTER DELETE ON profile
BEGIN
  DELETE FROM offline_pack_owner_generation WHERE owner_id = OLD.owner_id;
END;
