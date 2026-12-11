-- Mirrors catalog 0184 (CORE-0410) in the owning Library plane.
-- Sample aspect ratio and field order per video stream (CORE-0410): the
-- ffprobe sample_aspect_ratio ("32:27") and field_order ("tt", "progressive")
-- strings. A transcode deinterlaces an interlaced source and squares the
-- pixels of an anamorphic one from these. Empty means "not reported"; existing
-- rows stay empty (progressive, square pixels) until a rescan re-probes the file.
ALTER TABLE media_file_stream ADD COLUMN sample_aspect_ratio TEXT NOT NULL DEFAULT '';
ALTER TABLE media_file_stream ADD COLUMN field_order TEXT NOT NULL DEFAULT '';
