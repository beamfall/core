-- CORE-245: the public Media id of a Live Source must not be an offline
-- equality oracle for a low-entropy provider key. The server scope is public
-- identity state; HMAC keys remain in the owner-only secrets store.
CREATE TABLE live_source_identity_scope (
  singleton INTEGER NOT NULL PRIMARY KEY CHECK (singleton = 1),
  server_scope TEXT NOT NULL UNIQUE CHECK (length(server_scope) = 64)
);
INSERT INTO live_source_identity_scope(singleton, server_scope)
VALUES (1, lower(hex(randomblob(32))));

-- A key generation's domain-separated HMAC alias resolves to the canonical
-- Media. Rotation adds a new alias without changing that Media id, preserving
-- every dependent row. At most one alias per Media/generation is allowed.
CREATE TABLE live_source_identity_alias (
  media_id TEXT NOT NULL REFERENCES live_source(media_id) ON DELETE CASCADE,
  key_version INTEGER NOT NULL CHECK (key_version > 0),
  identity BLOB NOT NULL CHECK (length(identity) = 32),
  PRIMARY KEY (key_version, identity),
  UNIQUE (media_id, key_version)
);
CREATE INDEX live_source_identity_alias_media ON live_source_identity_alias(media_id);
