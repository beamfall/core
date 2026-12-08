## ADDED Requirements

### Requirement: New backup recipients support a hybrid post-quantum wrap suite

A newly provisioned Backup Key SHALL deterministically derive two domain-separated recipient key
pairs: the existing X25519 recipient and an ML-KEM-768 + X25519 hybrid HPKE recipient. The running
server SHALL persist public recipient material only.

#### Scenario: Private material stays out of persistent server state

- **WHEN** a hybrid recipient is provisioned
- **THEN** the human Backup Key and all private recipient material remain outside persistent server state except for the existing confirmation escrow

#### Scenario: Installed hybrid recipient fences older binaries and downgrade

- **WHEN** a hybrid recipient has been successfully installed
- **THEN** binaries that do not understand the hybrid recipient are fenced
- **AND** the recipient cannot be replaced with a legacy-only recipient through the normal storage API

#### Scenario: A newly provisioned key writes a hybrid envelope

- **WHEN** a new Backup Key is provisioned and the server writes a context-bound backup
- **THEN** its DEK is wrapped to the hybrid recipient and no private recipient bytes are persisted

#### Scenario: A legacy public recipient remains usable

- **WHEN** an existing installation has only its legacy X25519 public recipient
- **THEN** it can keep writing and restoring legacy envelopes without inventing a hybrid key

#### Scenario: An owner upgrades a legacy recipient explicitly

- **WHEN** the stopped server's owner supplies the matching saved Backup Key to the offline upgrade command
- **THEN** the server adds only the derived public hybrid recipient, rejects a non-matching key, and does not rewrite historical ciphertext

#### Scenario: Hybrid recipient installation is interrupted

- **WHEN** installing or upgrading a hybrid public recipient fails between its public-file updates
- **THEN** the previous legacy recipient remains unchanged or the mixed state fails closed, and the server does not silently resume legacy-only writes for the requested hybrid recipient

#### Scenario: An older binary is started after hybrid upgrade

- **WHEN** an installation with a successfully persisted hybrid recipient is opened by a binary that understands only the legacy public-key serialization
- **THEN** that binary fails to load the recipient instead of silently writing a classical-only backup

#### Scenario: Code attempts to downgrade a hybrid recipient

- **WHEN** the normal public-key storage API is asked to replace an installed hybrid recipient with a legacy-only recipient
- **THEN** it rejects the change and leaves the hybrid recipient usable

### Requirement: The hybrid suite is versioned and context bound

The hybrid envelope SHALL identify one fixed ML-KEM-768 + X25519 HPKE suite using HKDF-SHA-256 and
AES-256-GCM. Its authenticated inputs SHALL include the BBK1 magic and version, suite identifier,
complete recipient public key, recipient fingerprint and immutable backup identity. The HPKE KEM
ciphertext and AEAD ciphertext SHALL be authenticated by the HPKE construction. A reader SHALL use
the declared version only and SHALL NOT sniff or retry another suite after authentication fails.

#### Scenario: Header downgrade is rejected

- **WHEN** an attacker changes a hybrid envelope version or suite identifier to a legacy value
- **THEN** restore fails before returning plaintext and does not retry a classical unwrap

#### Scenario: Backup identity substitution is rejected

- **WHEN** a hybrid envelope is restored under a different backup identity
- **THEN** restore fails before returning plaintext

#### Scenario: Recipient substitution is rejected

- **WHEN** recipient public bytes or their fingerprint are replaced or mixed between keys
- **THEN** restore fails before returning plaintext

### Requirement: Restore is dual-read and non-destructive

Restore SHALL continue to accept structurally and cryptographically valid BBK1 v1, v2 and v3
envelopes while accepting the new hybrid version. It SHALL reject unknown versions, impossible
lengths, truncated KEM or AEAD ciphertext, malformed keys and algorithm-confused fields as corrupt
or unwrappable without modifying the source envelope.

#### Scenario: Historical backup remains restorable

- **WHEN** the owner supplies the correct Backup Key for a valid BBK1 v1-v3 envelope
- **THEN** restore returns the original payload without migrating or rewriting the envelope

#### Scenario: Malformed hybrid envelope fails closed

- **WHEN** a hybrid KEM ciphertext, AEAD ciphertext, public key or fixed-length field is malformed
- **THEN** no plaintext is returned and the source ciphertext remains unchanged

### Requirement: Hybrid wrapping stays within the NAS backup budget

The hybrid recipient derivation, DEK wrap and DEK unwrap SHALL have deterministic size limits and a
focused benchmark. The implementation SHALL avoid work proportional to the backup payload size and
SHALL document its fixed envelope overhead and measured time/allocations before merge. On the
single-core slower-NAS benchmark profile, wrap and unwrap SHALL each remain within 50 ms/op and
256 KiB/op.

#### Scenario: Large backup does not amplify wrap work

- **WHEN** two backups with different payload sizes use the same hybrid recipient suite
- **THEN** recipient derivation and DEK wrap work remain fixed-size and payload streaming remains unchanged
