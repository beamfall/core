## ADDED Requirements

### Requirement: A still and its short motion clip read as one Media

A scan SHALL pair an image Media with the one untrashed video Media of 1 to 10 seconds in a
`.mov` container whose path matches the still's path except for the extension, ignoring case.
A basename matching more than one image Media or more than one clip SHALL pair nothing. The
still SHALL read with its own files as primary Parts and the clip as a motion Part, and
discovery Sources SHALL NOT list a clip whose still is untrashed. Pairing SHALL NOT move or
rewrite any file.

#### Scenario: A fixture pair yields one Media with two Parts

- **WHEN** a Library holding `IMG_0001.HEIC` and a 3-second `IMG_0001.MOV` is scanned
- **THEN** the still reads with a primary Part and a motion Part
- **AND** all-items lists the still but not the clip

#### Scenario: Unpairing on delete is recoverable

- **WHEN** the paired still is trashed
- **THEN** all-items lists the clip again
- **AND WHEN** the still is restored, the clip is hidden and the still reads with two Parts again
- **AND WHEN** the still is purged, the pair is dropped and the clip stays as its own Media

#### Scenario: Ambiguous or long clips stay unpaired

- **WHEN** a basename matches two image Media, or the clip runs longer than 10 seconds, or the
  clip sits in another folder
- **THEN** no pair is recorded

#### Scenario: A viewer who cannot see the Library reads no Parts

- **WHEN** a viewer whose filter hides the Library asks for the still's Parts
- **THEN** the read fails as not found

### Requirement: Media reads expose a still's motion clip to the viewer who can see it

The `media(id)` read of an image Media SHALL carry `motionPart { mediaID durationMs }` naming
its paired motion clip when the requesting viewer's LibraryFilter shows both the still and the
clip. A video Media and an unpaired image SHALL carry no `motionPart`, and a still the filter
hides SHALL read as unknown media.

#### Scenario: A visible pair names its clip

- **WHEN** a viewer reads the paired still with `media(id)`
- **THEN** `motionPart` names the clip's Media and its duration in milliseconds

#### Scenario: A hidden still leaks nothing

- **WHEN** a viewer whose filter hides the Library reads the paired still
- **THEN** the read fails as unknown media and no `motionPart` is returned
