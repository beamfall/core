## ADDED Requirements

### Requirement: Hybrid recipients for encrypted library sets

The production directory sealer SHALL require the hybrid ML-KEM-768 and X25519
recipient for new Backup Sets containing encrypted Library catalogs. Historical
envelopes SHALL remain readable with the correct Backup Key.

#### Scenario: An installation retains only its legacy public recipient
- **WHEN** the server attempts a new Backup Set containing an encrypted Library
- **THEN** it requests a recipient upgrade without publishing a classical-only set
- **AND** the owner can still restore historical sets and upgrade the recipient
