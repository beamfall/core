-- CORE-4256: item problem reports. A Profile reports a problem with one Media
-- item under a closed category; admins comment and resolve or reopen it.
-- library_id is the Media's Library at report time, the reveal anchor every
-- read filters on. Only shared-catalog Media can be reported, so the media
-- reference is a real foreign key and a purged item takes its reports with it.
CREATE TABLE IF NOT EXISTS item_report (
  id TEXT PRIMARY KEY,
  media_id TEXT NOT NULL REFERENCES media(id) ON DELETE CASCADE,
  library_id TEXT NOT NULL,
  reporter_profile_id TEXT NOT NULL REFERENCES profile(id) ON DELETE CASCADE,
  category TEXT NOT NULL CHECK (category IN ('video', 'audio', 'subtitles', 'metadata', 'other')),
  comment TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  resolved_at_ms INTEGER
);

CREATE INDEX IF NOT EXISTS idx_item_report_status_created
  ON item_report(status, created_at_ms DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_item_report_reporter_created
  ON item_report(reporter_profile_id, created_at_ms DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_item_report_media
  ON item_report(media_id);

-- Admin comments on a report, oldest first. author_profile_id is the admin's
-- Profile; it stays when that Profile is removed so the thread reads whole.
CREATE TABLE IF NOT EXISTS item_report_comment (
  id TEXT PRIMARY KEY,
  report_id TEXT NOT NULL REFERENCES item_report(id) ON DELETE CASCADE,
  author_profile_id TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at_ms INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_item_report_comment_report
  ON item_report_comment(report_id, created_at_ms, id);
