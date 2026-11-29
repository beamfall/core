-- CORE-2965: remote documents a feed item links for its Media item (a chapters
-- document, a transcript), fetched by the subscription poller and kept whole
-- so reads parse them without another fetch. One row per Media item and kind;
-- source_url is the URL it came from, so an unchanged URL is not refetched. A
-- body that parsed to nothing is kept too. Encrypted Libraries refuse
-- Subscriptions, so their Media never get rows here.
CREATE TABLE media_document (
  media_id TEXT NOT NULL REFERENCES media(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('chapters', 'transcript')),
  source_url TEXT NOT NULL CHECK (source_url <> ''),
  media_type TEXT NOT NULL DEFAULT '',
  body BLOB NOT NULL,
  fetched_at_ms INTEGER NOT NULL,
  PRIMARY KEY (media_id, kind)
) WITHOUT ROWID;
