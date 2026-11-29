-- CORE-2654: cover the per-device retained grant session lookup during revocation.
CREATE INDEX idx_stream_token_ledger_device_session ON stream_token_ledger (device_id, session_id);
