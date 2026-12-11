## ADDED Requirements

### Requirement: A manager can rotate a photo without changing its file

A manager SHALL be able to turn a photo by whole quarter turns through `rotateMedia`. The server
SHALL store the accumulated turn per Media, SHALL apply it to the poster and every served
derivative, and SHALL NOT modify the original file. The override SHALL survive rescans.

#### Scenario: Rotate then rescan

- **WHEN** a manager rotates a photo one quarter turn clockwise and the Library is rescanned
- **THEN** the poster and `w400`/`w1920` derivatives stay turned and the original file bytes are
  unchanged

#### Scenario: Turns accumulate and cancel

- **WHEN** a manager rotates a photo by 1, then by -1
- **THEN** the stored override is cleared and the derivatives return to the file's own orientation

#### Scenario: Not a manager, not a photo, out of range

- **WHEN** a non-manager calls `rotateMedia`, or the Media is not a photo, or `quarterTurns` is
  0 or outside -3..3
- **THEN** the call is refused and nothing is stored
