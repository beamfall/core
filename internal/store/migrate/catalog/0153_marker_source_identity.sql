-- CORE-2965: keep the original source identity when editing an ordinal-ID marker.
ALTER TABLE marker ADD COLUMN source_marker_id TEXT;

CREATE INDEX marker_source_id_idx ON marker(source_marker_id)
    WHERE source_marker_id IS NOT NULL;
