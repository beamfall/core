## ADDED Requirements

### Requirement: Durable signatures have a canonical algorithm-agile extension

Core SHALL define a versioned multi-signature container whose entries carry an explicit algorithm,
key ID and base64url signature. The container SHALL require a strictly increasing canonical order,
reject duplicate algorithm/key pairs, reject unknown algorithms and versions, and bound entry count,
key ID length and decoded signature length before cryptographic verification. Version 1 SHALL admit
only `Ed25519` and `ML-DSA-65` identifiers.

The bytes covered by an entry SHALL be a length-prefixed encoding of a fixed Beamfall domain, the
container version, the owning protocol's fixed domain and the owning statement's existing canonical
payload. A signature for one protocol SHALL NOT verify as a signature for another.

#### Scenario: Entry order is not malleable

- **WHEN** a container carries valid-looking entries outside canonical algorithm/key order
- **THEN** it is rejected rather than reordered during verification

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

### Requirement: Cross-language vectors pin the contract

Core SHALL publish a schema and deterministic vectors covering canonical encoding, domain separation,
Ed25519 verification, an ML-DSA-65-shaped entry, and every structural rejection class. The contract
SHALL document conservative encoded-size and verification-work budgets suitable for slower NAS and
mobile consumers.

#### Scenario: Independent consumers reproduce the signing input

- **WHEN** a consumer implements the published length-prefix rules
- **THEN** it produces the exact signing-input bytes and SHA-256 digest in the golden vector
