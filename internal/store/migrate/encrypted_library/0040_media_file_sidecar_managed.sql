-- Mirror catalog 0194: server-managed subtitle sidecars (CORE-3103).
ALTER TABLE media_file_sidecar_caption ADD COLUMN managed_library_id TEXT NOT NULL DEFAULT '' CHECK (length(managed_library_id) <= 256);
