## ADDED Requirements

### Requirement: Backup freshness is anchored outside replaceable storage

Normal restore SHALL compare a candidate's authenticated freshness receipt with a trusted monotonic
high-water receipt obtained outside the attacker-replaceable bucket and restored data set. A receipt
stored beside the envelope SHALL NOT by itself establish freshness. Wall-clock time SHALL NOT decide
whether an envelope is current.

#### Scenario: Older valid envelope and receipt are replayed together

- **WHEN** storage returns an older cryptographically valid envelope and its matching valid receipt
  below the independently stored high-water generation
- **THEN** normal restore rejects the replay before publishing plaintext

#### Scenario: Trusted state is absent on a fresh install

- **WHEN** a fresh install has only bucket objects and no independently imported high-water receipt
- **THEN** normal restore fails closed instead of treating the bucket's newest-looking receipt as trusted

### Requirement: Freshness receipts are canonical, bounded and fully bound

A receipt SHALL bind its version, authority, authority key epoch, key ID, backup ID, positive
generation, complete envelope SHA-256 and expected minimum BBK1 envelope version under one
domain-separated proof. Its parser SHALL bound every variable field, reject malformed or
non-canonical input before proof verification, and reject trailing data.

#### Scenario: Envelope or backup identity is substituted

- **WHEN** an attacker pairs a valid receipt with a different envelope digest or backup ID
- **THEN** restore rejects it even if both envelopes decrypt under the same Backup Key

#### Scenario: Receipt parser receives hostile lengths

- **WHEN** a receipt declares an oversized field, proof, truncated value, unknown format or trailing bytes
- **THEN** parsing fails with bounded memory and no proof verification

### Requirement: Monotonic policy rejects replay, equivocation and downgrade

Normal restore SHALL reject a candidate below the trusted generation, key epoch or minimum BBK1
version. The same generation SHALL be retryable only for the byte-identical claim; a different
digest or policy at that generation SHALL be rejected as equivocation. Generation SHALL remain
monotonic across key rotation, and the verifier SHALL bind each accepted key to the exact authority
and key epoch.

#### Scenario: Hybrid backup is replaced by a valid legacy envelope

- **WHEN** the trusted high-water receipt requires BBK1 v4 and storage presents a valid v1-v3 envelope
- **THEN** normal restore rejects the downgrade before returning plaintext

#### Scenario: Same generation names different ciphertext

- **WHEN** two valid-looking receipts use the same authority, backup ID and generation but differ in digest or policy
- **THEN** restore reports equivocation and advances no trusted state

#### Scenario: Old authority key is replayed after rotation

- **WHEN** a receipt uses a key or key epoch below the trusted high-water floor
- **THEN** normal restore rejects it even if the old proof remains cryptographically valid

### Requirement: Historical recovery is explicit and cannot lower the anchor

An operator MAY deliberately authorize a verified historical envelope in a separate recovery mode.
That mode SHALL still verify authority, receipt proof, backup ID and envelope digest, SHALL be
clearly identified as rollback, and SHALL NOT lower or replace trusted high-water state.

#### Scenario: Operator deliberately restores an older offline copy

- **WHEN** the operator explicitly selects historical recovery and supplies a verified older receipt and envelope
- **THEN** restore may return that historical plaintext while retaining the newer trusted high-water receipt

### Requirement: Trusted state has bounded lifecycle and recovery semantics

High-water storage SHALL use authenticated admission and serialized compare-and-advance, cap IDs and
update rates per authority, and ignore attacker-controlled bucket listings for allocation. Recovery
exports SHALL authenticate the current receipt and trust roots. Deleting or losing trusted state
SHALL be treated as a security reset requiring authenticated import or explicit historical recovery.

#### Scenario: Bucket floods backup identifiers

- **WHEN** an attacker lists arbitrarily many receipt-shaped bucket keys
- **THEN** the trusted store allocates no rows merely from the listing and remains within its configured bound

#### Scenario: Local freshness state is deleted

- **WHEN** the owner deletes the external high-water state without importing a trusted replacement
- **THEN** normal restore fails closed and explains the explicit recovery choices

