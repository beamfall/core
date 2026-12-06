## ADDED Requirements

### Requirement: OIDC discovery validates issuer identity and endpoint transport

`internal/oidc` SHALL fetch OpenID Connect discovery documents over bounded HTTP responses, enforce
HTTPS endpoints unless explicit loopback development mode is enabled, reject URL userinfo, verify
that discovered `issuer` exactly matches the configured issuer identifier, and require `S256`
PKCE support whenever `code_challenge_methods_supported` is advertised.

#### Scenario: Issuer mismatch fails discovery closed

- **WHEN** a discovery response returns an `issuer` different from the requested issuer
- **THEN** `Discover` returns `ErrDiscoveryFailed` without returning metadata

#### Scenario: Insecure non-loopback endpoint is rejected

- **WHEN** an issuer or discovered endpoint uses plain HTTP on a non-loopback host
- **THEN** validation fails with `ErrUnsafeEndpoint`

### Requirement: PKCE transactions are single-use, bounded, and expire with TTL

`TransactionStore` SHALL issue high-entropy `state`, `nonce`, and `S256` PKCE `code_verifier` values,
bound stored transaction lifetime, prune expired entries, and delete each transaction atomically on
first `Consume`.

#### Scenario: Replaying a consumed or expired state fails

- **WHEN** `Consume` is called twice with the same `state`, or after TTL expiration
- **THEN** the second or expired call fails with `ErrInvalidTransaction` or `ErrExpiredTransaction`

### Requirement: ID-token verification rejects algorithm confusion and embedded keys

`Verifier` SHALL verify ID tokens against cached or rotated JWKS keys using only explicit asymmetric
signing algorithms (`RS256`/`384`/`512`, `PS256`/`384`/`512`, `ES256`/`384`/`512`, `EdDSA`), reject
`alg: none`, symmetric HMAC algorithms, embedded `jwk`/`jku`/`x5u`/`x5c`/`crit` headers, weak RSA keys,
off-curve EC coordinates, missing or mismatched `nonce`, invalid `iss`/`aud`/`azp`, and expired
tokens, and rate-limit forced JWKS refreshes on unknown `kid`.

#### Scenario: Embedded key or HMAC algorithm is rejected

- **WHEN** an ID token carries `alg: none`, `alg: HS256`, or header parameters `jwk`/`jku`/`x5u`/`x5c`
- **THEN** `VerifyIDToken` rejects the token without trusting header keys
