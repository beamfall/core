## ADDED Requirements

### Requirement: Durable signatures have a canonical algorithm-agile extension

Core SHALL define a versioned multi-signature container whose entries carry an explicit algorithm,
key ID and base64url signature. The container SHALL require a strictly increasing canonical order,
reject duplicate algorithm/key pairs, reject unknown algorithms and versions, and bound entry count,
key ID length and decoded signature length before cryptographic verification. Key IDs SHALL use the
contract's non-escaping ASCII identifier set. Version 1 SHALL admit only `Ed25519` and `ML-DSA-65`.

#### Scenario: Entry order is not malleable

- **WHEN** a container carries valid-looking entries outside canonical algorithm/key order
- **THEN** it is rejected rather than reordered during verification

### Requirement: Extension signatures bind their protocol and identity

The bytes covered by an entry SHALL be a length-prefixed encoding of a fixed Beamfall domain, the
container version, the owning protocol's fixed domain, the algorithm, the key ID and the owning
statement's existing canonical payload. A signature for one protocol SHALL NOT verify as a
signature for another.

#### Scenario: Algorithm confusion fails closed

- **WHEN** an entry's algorithm, key ID or domain is substituted without replacing its signature
- **THEN** the signing input changes and validation or verification fails

### Requirement: Signature agility does not weaken the active trust policy

Release, update, plugin, Integration Worker and Offline Pack readers SHALL continue to require and
verify their existing Ed25519 fields exactly as before. The new container is an optional extension
until a later governed change provisions post-quantum trust roots and changes acceptance policy.
An absent extension SHALL preserve legacy behavior; a present malformed extension SHALL be rejected
by consumers that opt into parsing it and SHALL NOT make a failed legacy signature acceptable.

#### Scenario: Legacy statement remains readable

- **WHEN** a statement contains only its existing valid Ed25519 signature
- **THEN** its current verification result is unchanged

#### Scenario: Extension cannot rescue a bad legacy signature

- **WHEN** the existing Ed25519 signature fails but an extension is present
- **THEN** current acceptance still fails

### Requirement: The container does not imply an anti-stripping policy

Core SHALL treat the extension as non-authoritative until a later governed rollout supplies an
authenticated policy naming the exact required algorithm/key tuples. That rollout SHALL scope key
lookup by algorithm and key ID and require both classical and post-quantum signatures during the
transition; it SHALL NOT accept merely any one valid entry. Unknown algorithms SHALL never satisfy
a policy requirement.

#### Scenario: Optional PQ entry is removed under legacy policy

- **WHEN** an extension is removed while the legacy-only policy is active
- **THEN** the existing Ed25519 result is unchanged and Core makes no PQ-protection claim

### Requirement: Cross-language vectors pin the contract

Core SHALL publish a schema and deterministic vectors covering canonical encoding, domain separation,
Ed25519 verification, an ML-DSA-65-shaped entry, and every structural rejection class. The contract
SHALL document conservative encoded-size and verification-work budgets suitable for slower NAS and
mobile consumers.

#### Scenario: Independent consumers reproduce the signing input

- **WHEN** a consumer implements the published length-prefix rules
- **THEN** it produces the exact signing-input bytes and SHA-256 digest in the golden vector
