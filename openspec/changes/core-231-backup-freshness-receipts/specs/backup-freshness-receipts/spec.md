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
non-canonical input before proof verification, reject non-ASCII identifiers, and reject trailing data.

#### Scenario: Envelope or backup identity is substituted

- **WHEN** an attacker pairs a valid receipt with a different envelope digest or backup ID
- **THEN** restore rejects it even if both envelopes decrypt under the same Backup Key

#### Scenario: Receipt parser receives hostile lengths

- **WHEN** a receipt declares an oversized field, proof, truncated value, unknown format or trailing bytes
- **THEN** parsing fails with bounded memory and no proof verification

#### Scenario: Caller metadata disagrees with stored envelope bytes

- **WHEN** caller-supplied version or digest metadata disagrees with the exact parsed BBK1 bytes
- **THEN** restore derives both values from the exact bytes and rejects the mismatched receipt

#### Scenario: Bucket object changes after freshness authorization

- **WHEN** storage can return different bytes for the same key between reads
- **THEN** restore consumes the same immutable staged stream that was hashed and never refetches by key

#### Scenario: Envelope stream is canceled

- **WHEN** request cancellation occurs while hashing a large or unbounded envelope stream
- **THEN** hashing stops with the context error and no restore is authorized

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

#### Scenario: Authority refreshes a nondeterministic proof

- **WHEN** two verified receipts contain the same canonical claim with different opaque proof bytes
- **THEN** compare-and-advance treats them as one idempotent state rather than equivocation

### Requirement: Historical recovery is explicit and cannot lower the anchor

An operator MAY deliberately authorize a historical envelope in a separate recovery mode. When a
receipt and trust root are present, that mode SHALL still verify authority, receipt proof, backup
ID and envelope digest. The path SHALL be clearly identified as rollback and SHALL NOT lower or
replace trusted high-water state.

#### Scenario: Operator deliberately restores an older offline copy

- **WHEN** the operator explicitly selects historical recovery and supplies a verified older receipt and envelope
- **THEN** restore may return that historical plaintext while retaining the newer trusted high-water receipt

### Requirement: Unanchored disaster recovery preserves offline continuity

When no receipt or trust root survives, historical mode MAY explicitly use ADR-0115's BBK1
ciphertext-plus-Backup-Key recovery path. It SHALL state that replay detection is unavailable,
SHALL require BBK1 authentication before returning plaintext, and SHALL establish no trusted
freshness state from the attacker-replaceable bucket.

#### Scenario: Every freshness anchor is lost during disaster recovery

- **WHEN** no receipt or trust root survives but the operator deliberately selects unanchored historical recovery and supplies valid BBK1 ciphertext plus its Backup Key
- **THEN** restore may authenticate and recover the BBK1 plaintext, clearly reports that replay detection was unavailable, and establishes no trusted freshness claim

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

