# Add a post-quantum-ready signature container

Ticket: CORE-3810 (`queue:core:main`).

## Why

Core's durable release, plugin, Integration Worker and Offline Pack statements bind their trust to
one Ed25519 signature field. Ed25519 remains the active acceptance policy, but the formats have no
unambiguous place to introduce an additional post-quantum signature before clients receive new
trust roots. Replacing fields in place would either break old readers or create an algorithm-
confusion downgrade.

## What Changes

- Define a versioned, canonical multi-signature container with explicit algorithm and key IDs.
- Domain-separate the bytes signed for each owning protocol and length-prefix every input.
- Publish cross-language golden vectors for Ed25519 plus ML-DSA-65-shaped entries.
- Reject duplicate, unknown, unsorted, oversized and non-canonical entries before verification.
- Add optional extension seams to Core-owned durable statement formats without changing their
  current Ed25519 acceptance or write policy.

## Non-goals

- No trust-policy switch: existing Ed25519 signatures remain required and authoritative.
- No ML-DSA private key provisioning or production signing in this change.
- No change to short-lived relay tokens, WebAuthn, provider JWTs or public certificates.
- No removal of legacy readers or fields.
- No in-place change to Offline Pack compact JWS. Its exact header/claim contract requires a
  separately versioned protocol change before it can assign a signature domain; the legacy reader
  remains byte-for-byte unchanged here.
