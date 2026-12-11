-- Admin API token expiry (CORE-4044). 0 means the token never expires, which
-- every token minted before this migration keeps. An agent-tier token is
-- minted with an expiry at most 90 days ahead; VerifyAPIToken refuses a token
-- at or past its expiry with the same generic error as a revoked one.
ALTER TABLE api_token ADD COLUMN expires_at_ms INTEGER NOT NULL DEFAULT 0;
