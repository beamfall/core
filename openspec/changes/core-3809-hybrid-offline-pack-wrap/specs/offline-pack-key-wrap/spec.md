## ADDED Requirements

### Requirement: Hybrid Offline Pack key wrapping is explicit and downgrade-bound

The server SHALL support a versioned Offline Pack key-wrap suite using HPKE
ML-KEM-768+P-256, HKDF-SHA-256 and AES-256-GCM. It SHALL write that suite only when the enrolled
client explicitly requests its exact suite identifier and supplies a canonical hybrid recipient
public key whose P-256 component equals the device key accepted by existing attestation. An absent
capability SHALL continue to produce the legacy P-256 envelope.

The signed manifest, envelope and authenticated transcript SHALL bind the exact suite, device
enrollment, recipient-key digest, manifest digest and revision. The server and clients SHALL reject
unknown suites, suite/envelope-version mismatch, a substituted recipient key, mixed legacy and
hybrid fields, altered context, truncated fields and trailing fields.

#### Scenario: Legacy client remains compatible

- **WHEN** an enrolled client creates an Offline Pack without the hybrid suite capability
- **THEN** the server emits the existing BFKW v1 envelope and existing clients can unwrap it

#### Scenario: Explicit hybrid client

- **WHEN** an enrolled client names the exact v2 suite and supplies a canonical hybrid public key
  whose P-256 component matches its attested device key
- **THEN** the server emits a BFKW v2 envelope bound to that suite, key and manifest context

#### Scenario: Capability or key mismatch

- **WHEN** the suite is unknown, the hybrid key is absent, or its P-256 component differs from the
  attested device key
- **THEN** pack creation fails before content is sealed and the server does not silently downgrade

#### Scenario: Existing pack restore

- **WHEN** a client reads an already-issued BFKW v1 pack after v2 is deployed
- **THEN** strict v1 validation and unwrap behavior are unchanged

### Requirement: Hybrid wrap vectors and resource budgets are portable

The repository SHALL publish deterministic vectors containing suite identifiers, recipient public
keys, transcripts, envelopes and expected content-encryption keys so Apple and Android can verify
independent implementations. Focused benchmarks SHALL record envelope size, wrap/unwrap latency and
allocations on the pinned Go toolchain, and the suite SHALL keep one wrap operation within the
Offline Pack build path rather than per media chunk.

#### Scenario: Cross-language vector

- **WHEN** a client processes the published hybrid vector
- **THEN** it derives the pinned recipient identifier and recovers the pinned 32-byte key, while
  every single-field transcript or envelope mutation is rejected
