## ADDED Requirements

### Requirement: Issue a single-use pack download grant

The `issueOfflinePackDownloadGrant(id: String!, mediaID: String!, partOrdinal: Int!)` mutation
SHALL require an authenticated enrolled device Session, a ready pack bound to its Profile and
attested Device, live access to the pack, and a matching frozen Media Part. Part 0 is the first Part.
It SHALL return an opaque `grant` and an `expiresAt` timestamp at most three minutes in the future.
The server SHALL persist a hash of the grant secret and audit issuance without logging the secret.

#### Scenario: Hand a request to the OS

- **WHEN** a member issues a download grant for their pack from its enrolled device
- **THEN** the member receives a credential scoped to that frozen Media Part and the issuing Session, Profile and Device

#### Scenario: A member Library is restricted at issuance

- **WHEN** any member Library is restricted in the issuance transaction
- **THEN** the server issues the grant only under an active Reveal and binds it to that Reveal

### Requirement: Bound grant issuance

The server SHALL rate-limit issuance before evaluating pack visibility and atomically limit each
Session's outstanding grants. Both limits SHALL return `THROTTLED`.

#### Scenario: Issuance is refused

- **WHEN** issuance is refused for a missing or hidden target, a policy denial, or a storage failure
- **THEN** the server returns `NOT_FOUND`, `FORBIDDEN`, or `INTERNAL`, respectively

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

- **WHEN** a credential is reused, expires, targets a different pack, Media or Part, or its Device or Profile is revoked
- **THEN** the server refuses the request without sending pack bytes

#### Scenario: Restrict, seal, or relock before redemption

- **WHEN** a member Library becomes restricted or sealed, the Session switches Profile, or Reveal ends for a pack that requires it
- **THEN** the server durably invalidates the affected outstanding grants, and unsealing or revealing again cannot revive them

#### Scenario: Session authorization refused

- **WHEN** the Session's managed Profile is outside its access schedule
- **THEN** redemption returns 403 with `X-Beamfall-Denial-Reason: ACCESS_SCHEDULE_ENDED`
- **AND** a session lookup storage failure returns a retryable server error
