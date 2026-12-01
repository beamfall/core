## ADDED Requirements

### Requirement: Encrypted Library artwork is sealed at the encrypt transition

When an encrypted Library is unsealed with its key, the server SHALL seal every active artwork slot
original and every kept upload original under `artwork/<mediaID>/` with the Library key before
derivative reconciliation, and SHALL remove every plaintext artwork file that remains for that
Media. Each seal SHALL replace the file atomically, and a file that is already sealed SHALL NOT be
sealed again.

#### Scenario: Encrypting a Library with an applied upload

- **WHEN** a Library with an applied uploaded poster is encrypted and provisioned
- **THEN** only the sealed poster original and the sealed upload original remain under the Media's artwork directory, and both decrypt to the uploaded bytes

#### Scenario: Interrupted seal resumes

- **WHEN** sealing fails partway through and the Library is unsealed again
- **THEN** the remaining plaintext members are sealed, already sealed members are left as they are, and no plaintext artwork remains

#### Scenario: Sized read of sealed artwork

- **WHEN** a client requests a resized bucket of a sealed artwork slot
- **THEN** the server serves the decrypted sealed original

### Requirement: Library key rotation rewraps sealed artwork

When an encrypted Library's key is rotated, the server SHALL rewrap the sealed artwork of every
Media that has live files in that Library under the new key.

#### Scenario: Rotation

- **WHEN** an encrypted Library's key is rotated
- **THEN** its sealed artwork originals decrypt only under the new key
