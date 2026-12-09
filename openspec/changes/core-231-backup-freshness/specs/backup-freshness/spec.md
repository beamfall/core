## ADDED Requirements

### Requirement: Backups record an authenticated freshness receipt

After the bucket confirms a backup write, the server SHALL persist a receipt outside the bucket
containing the backup ID, a generation one greater than the previous receipt for that ID (1 for
the first), the SHA-256 of the stored envelope bytes and the minimum accepted envelope version,
authenticated with a key derived from the Backup Key. A failed write SHALL NOT advance the receipt.

#### Scenario: Generation advances only after a confirmed write

- **WHEN** a backup under an existing backup ID completes and the bucket confirms it
- **THEN** the receipt's generation is one higher and its digest is that of the new envelope

#### Scenario: Failed upload keeps the previous receipt

- **WHEN** the bucket write fails
- **THEN** the receipt is unchanged

### Requirement: Checked restore refuses a rolled-back or replaced object

In checked mode, restore SHALL verify the receipt's authentication, then compare the stored
envelope's SHA-256 with the receipt's digest and its version with the receipt's minimum, before
releasing any plaintext. A mismatch SHALL fail with a freshness error that names the receipt
generation and does not reveal key material.

#### Scenario: Older valid v4 object replaced

- **WHEN** an attacker replaces the object with an earlier valid v4 envelope for the same backup ID
- **THEN** checked restore fails with a freshness error and writes no plaintext

#### Scenario: Legacy envelope after hybrid upgrade

- **WHEN** a valid v1-v3 envelope replaces a v4 object whose receipt requires version 4
- **THEN** checked restore fails with a freshness error

#### Scenario: Receipt tampered

- **WHEN** the receipt file fails authentication
- **THEN** checked restore fails and names a tampered receipt, not a rollback

### Requirement: Historical restore is explicit and reported

Restore SHALL offer a historical mode that skips the receipt comparison only when the caller
selects it, and the result SHALL state that freshness was not checked. The default SHALL be
checked mode.

#### Scenario: Operator restores an older generation on purpose

- **WHEN** the operator selects historical mode and the object is a valid older envelope
- **THEN** restore succeeds using only the Backup Key and the ciphertext, and reports freshness unchecked

### Requirement: Loss of receipt state is defined

If no receipt exists for a backup ID, checked restore SHALL fail with a missing-receipt error rather
than trusting the object. An operator-initiated adoption SHALL write a receipt for the current
object at generation 1 plus any known prior generation, and SHALL be recorded as adopted.

#### Scenario: Receipt directory lost after disk failure

- **WHEN** the receipt store is empty and checked restore is requested
- **THEN** restore fails with a missing-receipt error naming the historical and adopt options

### Requirement: Freshness needs no Beamfall service

Receipts, their verification and historical restore SHALL work with the Backup Key, the ciphertext
and local state only, and SHALL NOT call any Beamfall account or cloud service.

#### Scenario: Offline disaster recovery

- **WHEN** no Beamfall service is reachable
- **THEN** both checked and historical restore operate normally
