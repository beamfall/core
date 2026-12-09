-- ADR-0246 §4.2 steps 2 and 3 (CORE-3876): Library and Profile overrides for
-- the resolved Player Spec. NULL in an override column means "follow the
-- media" (Profile) or "follow the player" (Library); a row with every column
-- NULL is never kept.

-- Profile overrides per (profile, plugin, spec). plugin_id is '' for a host
-- preset resolution, whose spec_id is the preset name. The reserved spec_id
-- 'stage:video' (never a valid kebab-case spec id) holds the pre-ADR-0246
-- Profile skip interval, a fixed skip for every video-stage spec that an
-- explicit per-spec skip still beats.
CREATE TABLE IF NOT EXISTS profile_player_spec_override (
  profile_id TEXT NOT NULL REFERENCES profile(id) ON DELETE CASCADE,
  plugin_id TEXT NOT NULL,
  spec_id TEXT NOT NULL,
  skip_back INTEGER,
  skip_forward INTEGER,
  speed_default REAL,
  autoplay_next INTEGER CHECK (autoplay_next IS NULL OR autoplay_next IN (0, 1)),
  auto_skip_intro INTEGER CHECK (auto_skip_intro IS NULL OR auto_skip_intro IN (0, 1)),
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (profile_id, plugin_id, spec_id)
);

-- Manage > Library > Playback: an optional pin (a host preset or one spec of
-- the Library's plugin, never both) plus Library-level skips, starting speed
-- and play next.
CREATE TABLE IF NOT EXISTS library_playback_override (
  library_id TEXT PRIMARY KEY REFERENCES library(id) ON DELETE CASCADE,
  pin_preset TEXT,
  pin_spec_id TEXT,
  skip_back INTEGER,
  skip_forward INTEGER,
  speed_default REAL,
  autoplay_next INTEGER CHECK (autoplay_next IS NULL OR autoplay_next IN (0, 1)),
  updated_at_ms INTEGER NOT NULL,
  CHECK (pin_preset IS NULL OR pin_spec_id IS NULL)
);

-- Carry a skip interval the user set into the video-stage override. "default",
-- blanks and non-numbers stay "follow the media"; values clamp to the §3.3
-- 5-300 s bounds.
INSERT OR IGNORE INTO profile_player_spec_override(
  profile_id, plugin_id, spec_id, skip_back, skip_forward, updated_at_ms)
SELECT profile_id, '', 'stage:video',
       MIN(MAX(CAST(TRIM(value) AS INTEGER), 5), 300),
       MIN(MAX(CAST(TRIM(value) AS INTEGER), 5), 300),
       updated_at_ms
FROM profile_client_prefs
WHERE key = 'playback.skip-interval'
  AND TRIM(value) <> ''
  AND TRIM(value) NOT GLOB '*[^0-9]*'
  AND CAST(TRIM(value) AS INTEGER) > 0;
