-- CORE-2654: cover the per-device auth session lookup during revocation.
CREATE INDEX idx_auth_session_device_id ON auth_session (device_id, id);
