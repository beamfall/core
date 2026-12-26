## ADDED Requirements

### Requirement: Profile entry and Reveal PIN enrollment screens weak credentials

For an eligible Profile, the server SHALL require at least six letters or decimal digits to enroll or rotate an entry or Reveal PIN. It SHALL reject PINs consisting entirely of one repeated character or consecutive ascending or descending digits. Digit runs SHALL use steps of one without wrapping from 9 to 0 or 0 to 9. A GraphQL request rejected for PIN strength SHALL return `INVALID` without replacing the stored verifier.

#### Scenario: New PINs meet the enrollment policy

- **WHEN** an authorized caller sets either PIN to `246824` or `Ab42x7`
- **THEN** the server accepts the new PIN

#### Scenario: New PINs fail the enrollment policy

- **WHEN** an authorized caller sets either PIN to `7`, `2468`, `111111`, `aaaaaa`, `123456`, or `987654`
- **THEN** the server returns `INVALID` and leaves any previous PIN usable

### Requirement: Profile eligibility precedes PIN strength validation

The server SHALL check Profile eligibility before applying the enrollment policy for either PIN.

#### Scenario: A managed Profile cannot enroll a Reveal PIN

- **WHEN** an authorized caller submits `1234` as the Reveal PIN for a managed Profile
- **THEN** the server returns `FORBIDDEN` because the Profile has no Reveal path

### Requirement: PIN verification accepts existing credentials

The server SHALL apply the PIN policy only when setting or rotating a PIN. A stored verifier SHALL continue to accept its PIN, including a PIN that fails the current enrollment policy. Verification of a matching legacy SHA-256 Reveal PIN SHALL still upgrade the verifier to Argon2id without overwriting a concurrent rotation.

#### Scenario: Legacy Reveal verification upgrades a weak PIN

- **WHEN** Reveal verification succeeds with a pre-policy PIN stored with SHA-256
- **THEN** the server verifies the PIN and upgrades its verifier to Argon2id
- **AND** a subsequent verification still accepts the same PIN
