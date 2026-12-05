## ADDED Requirements

### Requirement: Hybrid Offline Pack wrapping requires an exact capability

The server SHALL write BFKW v2 only when the enrolled client supplies the exact v2 `wrapSuite` and
a canonical unpadded-base64url `hybridDevicePublicKey`. An absent capability SHALL write the legacy
BFKW v1 envelope. A key without v2, v2 without a key, an unknown spelling, or whitespace-normalized
spelling SHALL fail admission and SHALL NOT join a legacy queued build.

#### Scenario: Legacy client remains compatible

- **WHEN** an enrolled client creates an Offline Pack without the hybrid suite capability
- **THEN** the server emits the existing BFKW v1 envelope and existing clients can unwrap it

#### Scenario: Capability fields are mixed

- **WHEN** a client supplies only one v2 field or an inexact suite identifier
- **THEN** admission fails without silently producing or joining a v1 build

### Requirement: Hybrid recipients retain device attestation

The v2 recipient key SHALL be a canonical 1,184-byte ML-KEM-768 public key followed by a canonical
65-byte uncompressed SEC1 P-256 public key. Its P-256 component SHALL equal the device key accepted
by existing attestation. `device_kid` SHALL be SHA-256 over `BFOP-devkey-v2\0`, the exact suite, a
zero byte, and the 1,249-byte composite key.

#### Scenario: Explicit hybrid client

- **WHEN** an enrolled client names v2 and supplies a composite key whose P-256 component matches
  its attested key
- **THEN** the server emits a BFKW v2 envelope bound to the complete composite recipient key

#### Scenario: Attested component is substituted

- **WHEN** the composite key's P-256 component differs from the accepted device key
- **THEN** pack creation fails before content is sealed

### Requirement: Wrap validation is version-bound and fail-closed

The signed manifest and authenticated transcript SHALL bind the exact suite, envelope version,
device enrollment, recipient digest, manifest digest and revision. Readers SHALL dispatch by the
signed suite and exact envelope prefix, never length alone. Unknown suites, mixed versions,
substituted keys, altered context, malformed lengths and trailing fields SHALL fail closed.

#### Scenario: Replay context changes

- **WHEN** an envelope is replayed under another pack, profile, enrollment, manifest or revision
- **THEN** transcript validation or HPKE authentication rejects it

#### Scenario: Existing pack restore

- **WHEN** a client reads an already-issued BFKW v1 pack after v2 is deployed
- **THEN** strict v1 validation and unwrap behavior are unchanged

### Requirement: The BFKW v2 wire construction is frozen

The suite SHALL be `BFOP-HPKE-MLKEM768-P256-HKDF-SHA256-A256GCM-v2`, using Go 1.27.4's frozen
`draft-ietf-hpke-pq` KEM `0x0050`, KDF `0x0001` and AEAD `0x0002`. Any future final or changed
hybrid-KEM construction SHALL use a new Beamfall suite and envelope version rather than changing v2
in place. The v1 byte layout SHALL remain unchanged.

#### Scenario: BFKW v2 is serialized

- **WHEN** Core wraps a 32-byte CEK with v2
- **THEN** it emits prefix `42 46 4b 57 02 01 00 00`, 32-byte `device_kid`, 1,153-byte HPKE
  encapsulation, and 48-byte CEK ciphertext, for 1,241 bytes total

#### Scenario: The v2 transcript is serialized

- **WHEN** Core constructs v2 HPKE context
- **THEN** `info` is suite, zero, `device_kid`, zero, and exact AAD; AAD is `BFOP-aad-v2\0`, the
  envelope prefix, then the suite and existing seven claims as four-byte big-endian length plus bytes

### Requirement: Hybrid wrap vectors are portable

The repository SHALL publish a fixed Go 1.27.4 vector containing the suite identifiers, recipient
public key and seed, transcript, envelope, digest and expected CEK. Apple and Android SHALL consume
that vector before enabling the capability so an implementation-only round trip cannot hide wire
drift. Single-field transcript and envelope mutations SHALL be rejected.

#### Scenario: Cross-language vector

- **WHEN** a client processes the published hybrid vector
- **THEN** it derives the pinned recipient identifier and recovers the pinned 32-byte CEK

### Requirement: Hybrid wrap resource use is bounded

The encoded envelope SHALL be at most 2 KiB. Core SHALL perform one hybrid wrap per Offline Pack
revision, never per item or media chunk. Reference benchmarks on the pinned amd64 runner SHALL stay
within 25 ms and 1 MiB allocated heap for each wrap and unwrap. Slower NAS hardware SHALL NOT turn
these reference targets into a runtime refusal.

#### Scenario: Pack resource cost is bounded

- **WHEN** the server creates a hybrid Offline Pack with any supported item count
- **THEN** it performs exactly one hybrid CEK wrap and emits an envelope no larger than 2 KiB
