-- Generic Integration Worker state storage (plugin-scoped JSON records).
-- Stores durable plugin-owned operational records without adding domain-specific
-- tables to Beamfall Core. Purged when the owning plugin is uninstalled.

CREATE TABLE IF NOT EXISTS plugin_worker_state (
    plugin_id     TEXT NOT NULL,
    state_key     TEXT NOT NULL,
    value_json    BLOB NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    PRIMARY KEY (plugin_id, state_key)
);

CREATE INDEX IF NOT EXISTS idx_plugin_worker_state_updated
    ON plugin_worker_state(plugin_id, updated_at_ms DESC, state_key);
