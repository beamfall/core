## ADDED Requirements

### Requirement: A user rotation is applied without touching the original

An image Media SHALL carry an orientation override of 0, 90, 180 or 270 degrees clockwise.
Preview and thumbnail derivation SHALL apply it after the file's own EXIF orientation. Setting
it SHALL regenerate the derivatives and SHALL NOT modify the original file's bytes. A rescan of
the same file SHALL keep the override.

#### Scenario: Rotate then rescan keeps the override

- **WHEN** a user rotates an image Media by 90 degrees and its Library is rescanned
- **THEN** the override is still 90 and the derivatives stay rotated without being rebuilt

#### Scenario: Original bytes are unchanged

- **WHEN** an image Media is rotated and the rotation is later undone
- **THEN** the original file's SHA-256 is the same as before the first rotation

### Requirement: Only a viewer of the Media can rotate it

A rotate request SHALL be checked against the caller's Library visibility. A Media the caller
cannot see SHALL read as not found, and nothing SHALL be written or derived. A non-image Media
SHALL be refused.

#### Scenario: Another account's private image

- **WHEN** a caller whose filter hides the Media's Library asks to rotate it
- **THEN** the request fails, the override stays 0 and no derivative is scaled

### Requirement: Clients store a rotation through an absolute-angle mutation

The `rotateMedia` mutation SHALL accept only 0, 90, 180 or 270 and SHALL be refused for Profiles
without edit rights. It SHALL check the caller's Library visibility and SHALL return the stored
rotation with the new artwork version, so a client reloads the derivative by that version.

#### Scenario: A viewer Profile cannot rotate

- **WHEN** a Profile without edit rights calls `rotateMedia`
- **THEN** the call is forbidden and nothing is written

#### Scenario: An editor rotates in the web viewer

- **WHEN** an adult editor Profile presses R on a photo
- **THEN** the rotation is stored and the photo reloads at the new artwork version
