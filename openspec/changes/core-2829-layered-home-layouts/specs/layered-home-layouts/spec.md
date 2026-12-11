## ADDED Requirements

### Requirement: Home layouts resolve through ordered layers

The server SHALL compute a Profile's Home by applying, in order: the defaults
(core rows, pinned Smart Collection rows and Suggested first-party plugin
rows), the server template layout document, the Profile layout document, the
Library and Reveal access filter, and the active Home Focus mode's visibility.
A layout document SHALL NOT make visible any row whose source reads content
the Profile cannot access.

#### Scenario: Template row reaches a customised Profile

- **WHEN** a Profile has saved a customised Home and the Manager later adds a row to the server template
- **THEN** the Profile's Home includes the new row without the Profile editing again

#### Scenario: Profile cannot widen access

- **WHEN** a Profile document adds a row whose source reads a Library the Profile cannot see
- **THEN** that row is absent from the Profile's resolved Home

#### Scenario: Focus mode does not edit the document

- **WHEN** a Home Focus mode hides a row during its window
- **THEN** the row is absent from Home during the window and the Profile's stored layout document is unchanged

### Requirement: Layout documents store deltas with revisions

Each layout document SHALL store only the changes its layer makes: the
positions it sets, per-row hidden, title and parameter overrides, rows it
adds and rows it removes. Each save SHALL increment the document's revision
and record the actor, time and base revision. The server SHALL retain the 20
most recent revisions per scope, SHALL allow restoring any retained revision
as a new revision, and SHALL delete a Profile's documents and revisions with
the Profile's privacy footprint.

#### Scenario: Stale save is refused

- **WHEN** a client saves with a base revision older than the document's current revision
- **THEN** the save fails with `CONFLICT`, reports the current revision and changes nothing

#### Scenario: Reset is restorable

- **WHEN** a Profile resets its Home layout and then restores the revision before the reset
- **THEN** its Home matches the layout it had before the reset

### Requirement: Rows added upstream keep an anchored position

When a layer above contains a row that a lower layer's saved order does not
place, the server SHALL insert that row directly after the nearest preceding
upper-layer row that the lower layer does place, or first if there is none,
so every client renders the same order.

#### Scenario: New Suggested plugin row placement

- **WHEN** a first-party plugin with a Suggested row is enabled after a Profile reordered its Home
- **THEN** the plugin row appears after the row that precedes it in the default order, not at the end

### Requirement: Row keys are stable across upstream changes

Core rows SHALL keep their existing manifest Section IDs as keys. Other rows
SHALL use `library.<libraryID>.recent`, `smart.<collectionID>`,
`plugin.<pluginID>.<rowID>` or `custom.<random>`. A row whose source is gone
SHALL be skipped at resolution and kept in the document for 30 days.

#### Scenario: Plugin reinstall restores arrangement

- **WHEN** a plugin is uninstalled and reinstalled within 30 days
- **THEN** the Profile's saved position and overrides for that plugin's rows apply again

### Requirement: Plugins contribute Home rows only from the fixed vocabulary

A plugin MAY declare at most 8 Home row candidates using the existing
SectionSpec with kinds shelf, grid or list, and MAY mark at most 2 as
Suggested. A plugin row's source SHALL read only the plugin's own Library
kind. Only Suggested rows of first-party plugins SHALL join the defaults; all
other plugin rows SHALL appear only in the row catalog until a user or
Manager adds them.

#### Scenario: Third-party plugin installs without changing Home

- **WHEN** a third-party plugin declaring Suggested Home rows is installed
- **THEN** no Profile's Home changes and its rows appear in the row catalog

#### Scenario: Plugin row from an invisible Library

- **WHEN** a Profile cannot see the Library a plugin row reads
- **THEN** the row is neither on that Profile's Home nor in its row catalog

### Requirement: Manager locks are enforced at write time

A Manager SHALL be able to set a lock of mode `none`, `rows` or `all` on the
server template or on a single Profile. An edit that moves, hides or removes a
locked row, or any edit under `all`, SHALL fail with `LOCKED` and change
nothing. Managed Profiles SHALL be able to edit their own Home unless locked.

#### Scenario: Locked row cannot be hidden

- **WHEN** a Profile tries to hide a row the Manager locked
- **THEN** the edit fails with `LOCKED` and the row stays visible

### Requirement: Every editor applies the same operations

The web, Mac, iPad, Apple TV and Android phone editors SHALL express edits as
the same ordered operations (move, hide, show, add, remove, set parameters,
rename, set hero) against a base revision, keep edits pending until Save with
undo and redo, show a preview before adding or reconfiguring a row, and on
`CONFLICT` reload the document and reapply the pending operations that still
apply.

#### Scenario: Concurrent edit on two devices

- **WHEN** a Profile saves an edit on the Mac while pending edits exist on Android
- **THEN** saving on Android reloads the Mac's revision, reapplies the Android edits that still apply and names any that did not
