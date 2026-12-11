-- Mirrors catalog 0190 (CORE-2775) in the owning Library plane.
-- CORE-2775: byte-identical copies of one file at several paths. media_file
-- stays one row per content fingerprint (its UNIQUE content_fingerprint is the
-- FK target of the stream, font, sidecar caption and source-end tables), and
-- its path is the copy playback uses. Every other path holding the same bytes
-- gets a row here instead of overwriting that path, so a rescan no longer
-- flips the row between copies, folder browse lists every copy, and when the
-- playing copy goes missing a surviving one takes its place.
--
-- Append-only: existing media_file rows keep their path and every row hanging
-- off their fingerprint is untouched. A copy row carries only where the bytes
-- are and when a scan last saw them there; the stream inventory belongs to
-- the bytes and is shared through the fingerprint. ON DELETE CASCADE drops
-- the copies with their media_file row.
CREATE TABLE media_file_copy (
  path TEXT NOT NULL PRIMARY KEY,
  content_fingerprint TEXT NOT NULL
    REFERENCES media_file(content_fingerprint) ON DELETE CASCADE,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  mtime_ms INTEGER NOT NULL DEFAULT 0,
  last_seen_at_ms INTEGER NOT NULL
);
CREATE INDEX media_file_copy_fingerprint_idx ON media_file_copy(content_fingerprint);
