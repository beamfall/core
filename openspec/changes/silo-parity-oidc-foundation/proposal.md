# First-party OIDC single sign-on foundation

Tracking: Silo-parity wave S1 (first-party identity provider SSO foundation).

## Why

Silo supports OIDC SSO sign-in alongside local credentials, whereas Beamfall Core currently handles
local passwords, sessions, and pairing without first-party OIDC verification primitives. Operators
running Authentik, Keycloak, Authelia, Pocket ID, or Pocket/Dex on LAN/tailnet or public origins
need a safe, zero-dependency server verification core before wiring interactive login endpoints.

## What Changes

- Add leaf package `internal/oidc` (Go stdlib only, zero internal dependencies).
- Implement strict OIDC Discovery (`/.well-known/openid-configuration`) with exact issuer checks,
  HTTPS enforcement (explicit opt-in for loopback HTTP), and bounded reads.
- Implement thread-safe single-use `TransactionStore` generating cryptographic `state`, `nonce`, and
  PKCE `S256` `code_verifier`/`code_challenge` pairs with TTL expiration and bounded capacity.
- Implement bounded JWKS fetching with TTL caching, rate-limited key-rotation refresh, weak-key
  rejection (RSA < 2048 bits, invalid/infinity EC points via `crypto/ecdh`), and strict ID-token
  verification across `RS256`/`RS384`/`RS512`, `PS256`/`PS384`/`PS512`, `ES256`/`ES384`/`ES512`,
  and `EdDSA`.
- Implement authorization-code exchange helper and unambiguous `SubjectKey(issuer, subject)` binding.
- Allow `"oidc"` as a stdlib-only leaf in `internal/conformance/arch_test.go`.

## Non-goals

- HTTP login routes, session minting, and admin configuration UI are deferred to the server/web
  follow-up slice.
- No database migrations in this change.
