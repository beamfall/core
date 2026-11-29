## ADDED Requirements

### Requirement: Profile entry and Reveal PIN enrollment screens weak credentials

The server SHALL require a PIN of at least four characters, each a letter or decimal digit, when enrolling or rotating a Profile entry or Reveal PIN. It SHALL reject a PIN made up of one repeated character and a digits-only PIN whose entire value consists of consecutive ascending or descending digits. Digit runs SHALL use steps of one without wrapping from 9 to 0 or 0 to 9. A rejected GraphQL enrollment or rotation SHALL return `INVALID` without replacing a stored verifier.

#### Scenario: New PINs meet the enrollment policy

- **WHEN** an authorized caller sets either PIN to `2468` or `Ab42x7`
- **THEN** the server accepts the new PIN

#### Scenario: New PINs fail the enrollment policy

- **WHEN** an authorized caller sets either PIN to `7`, `1111`, `aaaa`, `1234`, `4321`, or `9876`
- **THEN** the server returns `INVALID` and leaves any previous PIN usable

### Requirement: PIN verification accepts existing credentials

The server SHALL apply the PIN policy only when setting or rotating a PIN. A stored verifier SHALL continue to accept its PIN, including a PIN that fails the current enrollment policy. Verification of a matching legacy SHA-256 Reveal PIN SHALL still upgrade the verifier to Argon2id without overwriting a concurrent rotation.

#### Scenario: Legacy Reveal verification upgrades a weak PIN

- **WHEN** Reveal verification succeeds with a pre-policy PIN stored with SHA-256
- **THEN** the server verifies the PIN and upgrades its verifier to Argon2id
- **AND** a subsequent verification still accepts the same PIN
