## ADDED Requirements

### Requirement: Detached release signature over a pinned artifact

A producer-owned single-file artifact in `contracts/registry.json` SHALL be signable with an
Ed25519 key held outside the source tree. The signature SHALL be a detached
`beamfall.contract-artifact-signature/v1` envelope at `<artifact>.sig.json` that covers the
boundary, artifact path, version and artifact sha256, and the registry row SHALL record the public
key and a key id derived from it under `releaseSigning`.

#### Scenario: Signed artifact verifies

- **WHEN** the operator signs an artifact whose bytes match the registry pin
- **THEN** the reference verifier accepts the artifact, row and envelope

#### Scenario: Corpus and pin replaced together

- **WHEN** an artifact and its registry pin are replaced together without the release key
- **THEN** the reference verifier rejects the old or rewritten envelope

#### Scenario: Registry key swapped

- **WHEN** a consumer passes its pinned producer key and the registry row records another key
- **THEN** the reference verifier rejects the publication even if that other key signed it

### Requirement: Key-free merge gate fails closed after publication

The merge gate SHALL verify release signatures with the recorded public key only. A row with no
`releaseSigning` key and no envelope SHALL be skipped. Once a row records a key, a missing or
non-verifying envelope SHALL fail the gate, and an envelope on a row with no recorded key SHALL
fail the gate.

#### Scenario: Not yet published

- **WHEN** a row records no key and has no envelope
- **THEN** the gate skips the row

#### Scenario: Envelope deleted after publication

- **WHEN** a row records a key and its envelope is missing
- **THEN** the gate fails

### Requirement: Operator-only signing step

The signing step SHALL run only at release time by the operator, SHALL read the seed from the
keychain without modifying it, and SHALL refuse bytes that do not match the registry pin or a key
other than the one the row records.

#### Scenario: Wrong key

- **WHEN** the operator signs with a key other than the row's recorded key
- **THEN** the signing step fails and writes no envelope
