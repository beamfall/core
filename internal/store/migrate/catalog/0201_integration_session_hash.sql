-- Old integration IDs were bearer credentials. Require a fresh sign-in;
-- leave enrolled sessions (including NULL kind) and durable keys alone.
DELETE FROM auth_session WHERE kind = 'integration';
ALTER TABLE auth_session ADD COLUMN integration_token_hash BLOB;
