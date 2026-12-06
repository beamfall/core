-- CORE-248: bounded Live Source lineup/guide pages use stable keysets. These
-- indexes let SQLite stop after the requested page plus one look-ahead row
-- instead of sorting a valid 5,000-source lineup or a large guide window.
CREATE INDEX live_source_library_position_media
  ON live_source(library_id, position, media_id);
DROP INDEX schedule_slot_library_start;
CREATE INDEX schedule_slot_library_start_media
  ON schedule_slot(library_id, start_ms, media_id);
