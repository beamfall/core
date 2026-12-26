-- CORE-5112: guest links. A link opens one Media or one Entity to someone with
-- no Device or Profile. Both the address and the guest credential are stored
-- only as SHA-256 hashes, and the password only as a slow salted verifier.
CREATE TABLE guest_link (
    id TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    password_verifier TEXT NOT NULL,
    library_id TEXT NOT NULL REFERENCES library(id) ON DELETE CASCADE,
    media_id TEXT,
    entity_id TEXT,
    title TEXT NOT NULL,
    created_by_profile_id TEXT NOT NULL,
    max_viewers INTEGER NOT NULL CHECK (max_viewers BETWEEN 1 AND 5),
    created_at_ms INTEGER NOT NULL,
    expires_at_ms INTEGER NOT NULL,
    stopped_at_ms INTEGER,
    last_used_at_ms INTEGER,
    CHECK ((media_id IS NULL) <> (entity_id IS NULL))
);

CREATE TABLE guest_session (
    id TEXT PRIMARY KEY,
    link_id TEXT NOT NULL REFERENCES guest_link(id) ON DELETE CASCADE,
    secret_hash TEXT NOT NULL UNIQUE,
    stream_generation BLOB NOT NULL CHECK (length(stream_generation) = 16),
    current_media_id TEXT,
    created_at_ms INTEGER NOT NULL,
    last_active_ms INTEGER NOT NULL DEFAULT 0,
    watching_until_ms INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX guest_session_link_idx ON guest_session(link_id, watching_until_ms);
