## ADDED Requirements

### Requirement: An unlocked encrypted Library can enroll a PIN that never suffices on disk

The server SHALL enroll a PIN of 6 to 12 digits only while a passphrase-mode encrypted Library is
unlocked and the request carries the passphrase or Recovery Key that unwraps its key bundle, SHALL
refuse auto (KEK) mode Libraries, SHALL
store no record that alone can unwrap the Library's data key, and SHALL keep the PIN unlock arm in
memory only, re-arming it on the next passphrase, Recovery Key or KEK unlock after a restart.

#### Scenario: Enroll while sealed

- **WHEN** an admin enrolls a PIN for a sealed encrypted Library
- **THEN** the request is refused with "unlock the library before enrolling a PIN"

#### Scenario: Enroll without the current passphrase

- **WHEN** an admin enrolls a PIN for an unlocked Library with no passphrase or Recovery Key, or a
  wrong one
- **THEN** the request is refused and no PIN is enrolled

#### Scenario: Enroll on an auto-mode Library

- **WHEN** an admin enrolls a PIN for an auto (KEK) mode Library
- **THEN** the request is refused with "a PIN needs a passphrase-mode library"

#### Scenario: Stored KDF parameters out of bounds

- **WHEN** the stored enrollment carries argon2id parameters outside the accepted bounds
- **THEN** the record is treated as corrupt and cleared on the next unlock

#### Scenario: Correct PIN unlocks

- **WHEN** a PIN was enrolled, the Library was locked, and the correct PIN is submitted
- **THEN** the Library unlocks and the status reports `pinEnrolled` and `pinArmed`

#### Scenario: Restart drops the arm

- **WHEN** the server restarts with a PIN enrolled
- **THEN** the PIN is refused until the Library is unlocked once with the passphrase

### Requirement: Wrong PINs are limited and a passphrase change removes the PIN

The server SHALL count each wrong or malformed PIN, SHALL apply doubling back-off from one second,
SHALL erase the PIN after five consecutive failures, and SHALL remove the PIN when the passphrase
changes or the Library is erased.

#### Scenario: Wrong PIN counts down

- **WHEN** a wrong PIN is submitted
- **THEN** the request fails with the attempts remaining and the next attempt inside the back-off
  window is throttled

#### Scenario: Limit reached

- **WHEN** the fifth consecutive wrong PIN is submitted
- **THEN** the PIN enrollment and arm are erased and only the passphrase unlocks

#### Scenario: Hidden or other-profile Library

- **WHEN** a caller who cannot see the Library calls a PIN mutation for it
- **THEN** the request is refused as an unknown library
