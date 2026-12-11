-- Mirrors catalog 0191 (CORE-4299) in the owning Library plane.
-- CORE-4299: sidecar tracks (captions, interactive tracks) discovered beside a
-- copy path in media_file_copy. Sidecar paths are relative to the file's
-- folder, so a copy in another folder carries its own sidecars here while the
-- recorded copy's sidecars stay in media_file_sidecar_caption.
--
-- Append-only: existing media_file, media_file_copy and
-- media_file_sidecar_caption rows are untouched. When a copy is promoted onto
-- media_file, its sidecars here replace media_file_sidecar_caption for that
-- fingerprint. ON DELETE CASCADE drops a copy's sidecars with its copy row.
CREATE TABLE media_file_copy_sidecar (
  path TEXT NOT NULL
    REFERENCES media_file_copy(path) ON DELETE CASCADE,
  rel_path TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'caption',
  format TEXT NOT NULL DEFAULT '',
  language TEXT NOT NULL DEFAULT '',
  is_forced INTEGER NOT NULL DEFAULT 0,
  is_sdh INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (path, rel_path)
);
