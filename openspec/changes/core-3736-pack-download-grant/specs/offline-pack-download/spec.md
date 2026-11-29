## ADDED Requirements

### Requirement: Issue a single-use pack download grant

The `issueOfflinePackDownloadGrant(id: String!)` mutation SHALL require an authenticated enrolled
device Session, a ready pack bound to its Profile and attested Device, and live access to the pack.
It SHALL return an opaque `grant` and an `expiresAt` timestamp at most three minutes in the future.
The server SHALL persist a hash of the grant secret and audit issuance without logging the secret.

#### Scenario: Hand a request to the OS

- **WHEN** a member issues a download grant for their pack from its enrolled device
- **THEN** the member receives a credential scoped to that pack and the issuing Profile and Device

### Requirement: Redeem one ciphertext request

`GET /api/pack/content/<pack_id>/<media_id>[/<part>]` SHALL accept the single-use grant in the
`X-Beamfall-Pack-Download-Grant` header without any Session, bearer, or device credential in
the request. It SHALL enforce the pack's current serving rules, atomically consume the grant
before sending ciphertext, audit redemption, and serve the response directly without redirecting
off-origin. Each further request, including another Part or a range retry, SHALL use a fresh grant.

#### Scenario: Concurrent redemption

- **WHEN** two otherwise valid requests present the same grant
- **THEN** exactly one can receive ciphertext

#### Scenario: Invalid grant

- **WHEN** a credential is reused, expires, targets a different pack, or its Device or Profile is revoked
- **THEN** the server refuses the request without sending pack bytes
