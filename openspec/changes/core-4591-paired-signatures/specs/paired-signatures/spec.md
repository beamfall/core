## ADDED Requirements

### Requirement: Paired signing roots
Core SHALL require valid Ed25519 and domain-separated ML-DSA-65 signatures for each paired identity selected by local trust policy.

#### Scenario: Stripped extension
- **WHEN** a release, plugin, catalog or revocation list with a paired signer loses its second signature
- **THEN** verification fails even when the Ed25519 signature is valid

#### Scenario: Legacy deployment
- **WHEN** an existing root has no companion key
- **THEN** its existing Ed25519 checks remain mandatory

### Requirement: Public proxy version
The public Compose check SHALL require a digest-pinned Caddy 2 release at least 2.10.

#### Scenario: Pinned old tag
- **WHEN** an operator renders a Caddy 2.9 image with a digest
- **THEN** validation fails

### Requirement: Provisioned node identity
Core SHALL issue a missing self-signed leaf from a provisioned PKCS#8 ML-DSA-65 key without changing existing enrollment pins or the default key type.

#### Scenario: Compatible client
- **WHEN** a node starts with only a private ML-DSA-65 identity key
- **THEN** the self-signed leaf supports a TLS 1.3 handshake and retains the same SPKI after restart
