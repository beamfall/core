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

### Requirement: Clients read the stored rotation and the web viewer saves Rotate

`media(id)` and the `rotateMedia` answer SHALL report a photo's stored override as `rotation`, in
clockwise degrees (90, 180 or 270), omitted when upright. The `rotateMedia` answer SHALL carry the
photo's artwork slots at their new artwork version. In the web image viewer, Rotate (button or
`R`) SHALL store one clockwise quarter turn through `rotateMedia` for a manager on a photo, and
SHALL stay a view-only turn for anyone else. The viewer SHALL apply `rotation` when it shows the
original file, since derivatives already carry it.

#### Scenario: Manager rotates in the web viewer

- **WHEN** a manager presses Rotate on a photo
- **THEN** the viewer calls `rotateMedia` with `quarterTurns: 1`, reloads the poster from the
  answer, and shows a failure toast if the save is refused
