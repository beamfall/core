## ADDED Requirements

### Requirement: A manager can combine Media into one multi-Part Media

The server SHALL offer a manager Session mutation `combineMedia(targetMediaID, sourceMediaIDs)`
that moves every live Part of each source Media onto the target, after the target's Parts and in
the order the sources are named, pins those Parts, and trashes each source. A profile's resume
point on a source SHALL be mapped onto the combined timeline when the durations are known. The
edit SHALL be recorded as an undoable batch.

#### Scenario: Two discs become one Media

- **WHEN** a manager combines disc two into disc one
- **THEN** disc one plays disc one's Parts then disc two's Parts
- **AND** a resume point 600 seconds into disc two becomes the target duration plus 600 seconds

#### Scenario: Undo restores the source

- **WHEN** a manager undoes the combine batch
- **THEN** each Part returns to its original Media and slot and the source leaves the trash

#### Scenario: A combined source cannot be restored alone

- **WHEN** a manager restores a combined source from the trash while its Parts live on the target
- **THEN** the restore is refused and the combine batch's undo remains the way back

### Requirement: A manager can split Parts out of a Media

The server SHALL offer `splitMedia(mediaID, partIDs)` that moves the named Parts into their own
Media, restoring the original source Media when the Parts came from a combine. Splitting every
Part out SHALL be refused.

#### Scenario: Split restores two Media

- **WHEN** a manager splits disc two's Part out of a combined Media
- **THEN** disc two is live again with its Part and its own resume point

### Requirement: A manager can reorder Parts and a rescan keeps the order

The server SHALL offer `reorderParts(mediaID, partIDs)` naming every live Part in its new order.
Edited Parts SHALL be pinned so a rescan refreshes their file details without regrouping or
reordering them.

#### Scenario: Reorder survives a rescan

- **WHEN** a manager reorders a Media's Parts and the Library is rescanned, with or without file
  changes
- **THEN** the Parts keep the manager's order and the combined source stays in the trash
