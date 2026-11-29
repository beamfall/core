-- CORE-3618 (offline ownership C1): give every Profile an immutable random
-- owner_id, retire deleted Profile IDs so a deleted ID is never issued again,
-- and mark sessions issued by POST /api/device/session as Profile-fixed.

ALTER TABLE profile ADD COLUMN owner_id TEXT NOT NULL DEFAULT '';
UPDATE profile SET owner_id = 'owner-' || lower(hex(randomblob(16))) WHERE owner_id = '';
CREATE UNIQUE INDEX profile_owner_id_unique ON profile(owner_id) WHERE owner_id <> '';

CREATE TABLE retired_profile_id (
  profile_id TEXT PRIMARY KEY CHECK (profile_id <> ''),
  owner_id TEXT NOT NULL DEFAULT '',
  retired_at_ms INTEGER NOT NULL
);
CREATE UNIQUE INDEX retired_profile_owner_id_unique ON retired_profile_id(owner_id) WHERE owner_id <> '';

CREATE TRIGGER profile_reject_retired_id_insert
BEFORE INSERT ON profile
WHEN EXISTS (SELECT 1 FROM retired_profile_id WHERE profile_id = NEW.id)
BEGIN
  SELECT RAISE(ABORT, 'profile id is retired');
END;

CREATE TRIGGER profile_reject_retired_owner_id_insert
BEFORE INSERT ON profile
WHEN NEW.owner_id <> '' AND EXISTS (SELECT 1 FROM retired_profile_id WHERE owner_id = NEW.owner_id)
BEGIN
  SELECT RAISE(ABORT, 'profile owner_id is retired');
END;

CREATE TRIGGER profile_assign_owner_id_insert
AFTER INSERT ON profile
WHEN NEW.owner_id = ''
BEGIN
  UPDATE profile SET owner_id = 'owner-' || lower(hex(randomblob(16)))
  WHERE id = NEW.id AND owner_id = '';
END;

CREATE TRIGGER profile_owner_id_immutable
BEFORE UPDATE OF owner_id ON profile
WHEN OLD.owner_id <> '' AND NEW.owner_id <> OLD.owner_id
BEGIN
  SELECT RAISE(ABORT, 'profile owner_id is immutable');
END;

ALTER TABLE auth_session ADD COLUMN profile_fixed INTEGER NOT NULL DEFAULT 0 CHECK (profile_fixed IN (0, 1));

CREATE TRIGGER auth_session_fixed_profile_immutable
BEFORE UPDATE OF profile_id ON auth_session
WHEN OLD.profile_fixed = 1 AND NEW.profile_id <> OLD.profile_id
BEGIN
  SELECT RAISE(ABORT, 'fixed session profile cannot be changed');
END;

CREATE TRIGGER auth_session_fixed_flag_immutable
BEFORE UPDATE OF profile_fixed ON auth_session
WHEN OLD.profile_fixed = 1 AND NEW.profile_fixed <> 1
BEGIN
  SELECT RAISE(ABORT, 'fixed session cannot become unfixed');
END;
