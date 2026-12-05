# Add capability-gated hybrid wrapping for Offline Packs

Ticket: CORE-3809 (`queue:core:main`).

## Why

Offline Pack content-encryption keys are currently wrapped only to an attested P-256 device key.
That remains interoperable and secure against classical attackers, but a captured pack can outlive
the confidentiality of classical elliptic-curve key agreement. New clients need a post-quantum
hybrid wrap without making existing Apple and Android packs unreadable.

## What Changes

- Add a versioned BFKW v2 suite using HPKE ML-KEM-768+P-256, HKDF-SHA-256 and AES-256-GCM.
- A client opts in explicitly by naming the v2 suite and supplying a canonical hybrid recipient
  public key whose P-256 component is the same key covered by existing device attestation.
- Legacy requests continue to write BFKW v1. Manifest and key serving remain dual-format, and
  verification dispatches strictly by the signed suite identifier.
- The v2 envelope and transcript bind the suite, device enrollment, hybrid recipient key digest,
  manifest digest and revision. Unknown suites, mixed v1/v2 fields, substituted keys, altered
  context and malformed lengths fail closed.
- Publish deterministic vectors and size/performance budgets for client implementations.

## Non-goals

- Existing packs are not rewritten and existing clients are not required to support the new suite.
- Device attestation formats are not replaced. The hybrid key's classical P-256 component must
  match the already-attested device key.
- This change does not migrate Offline Pack Ed25519 manifest signatures; signature agility is a
  separate rollout after hybrid confidentiality is interoperable.
