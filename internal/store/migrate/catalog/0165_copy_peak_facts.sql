-- Measured copy-video HLS peak evidence (CORE-3878, #220). One row per
-- (content fingerprint, algorithm version), written only after a complete
-- successful scan so a cancelled or failed scan leaves no partial fact.

CREATE TABLE IF NOT EXISTS copy_peak_facts (
    content_fingerprint TEXT    NOT NULL,
    algorithm           INTEGER NOT NULL,
    peak_bps            INTEGER NOT NULL CHECK (peak_bps > 0),
    average_bps         INTEGER NOT NULL CHECK (average_bps >= 0),
    segments            INTEGER NOT NULL CHECK (segments > 0),
    duration_ms         INTEGER NOT NULL CHECK (duration_ms > 0),
    measured_at_ms      INTEGER NOT NULL,
    PRIMARY KEY (content_fingerprint, algorithm)
);
