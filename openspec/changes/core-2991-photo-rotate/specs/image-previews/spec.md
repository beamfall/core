## ADDED Requirements

### Requirement: Orientation override

The server SHALL store at most one orientation override per image Media: a clockwise quarter turn
of 90, 180 or 270 degrees, set through the `setMediaRotation` mutation. A turn of 0 SHALL clear
it. A rescan of the same file SHALL keep the override. The mutation SHALL be gated like other
per-item curation edits and SHALL refuse non-image Media and any other turn.

#### Scenario: Rotate then rescan keeps the override

- **WHEN** a manager sets a photo's rotation to 90 and the Library is rescanned
- **THEN** `media(id)` still reports `rotation: 90`

#### Scenario: Invalid turn is refused

- **WHEN** a client sends `setMediaRotation` with `rotation: 45`
- **THEN** the server answers with an error and the stored override is unchanged

### Requirement: Derivatives apply the orientation override

Derivatives (the preview and every width bucket) SHALL apply a photo's orientation override after
the file's own orientation. Rendering them SHALL NOT modify the original file. A changed override
SHALL cause the derivatives to be rendered again.

#### Scenario: Original bytes are unchanged

- **WHEN** a photo's derivatives are rendered with a 90 degree override
- **THEN** the preview is turned a quarter clockwise and the source file's content hash is the
  same as before
