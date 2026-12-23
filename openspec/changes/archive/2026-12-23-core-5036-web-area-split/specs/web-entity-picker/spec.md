## MODIFIED Requirements

### Requirement: A picked item links to where it is edited

A picked item SHALL show an Open link to its viewer detail page and, for Media, an Edit link to
its item editor. In the item editor itself, the header that names the chosen item SHALL show the Open
link, and the Details tab stands in for the Edit link.

#### Scenario: Edit from a pick

- **WHEN** a manager picks a Media item in a field outside the item editor and follows Edit
- **THEN** the item editor opens on Details for that Media id

#### Scenario: Pick in the item editor

- **WHEN** a manager picks a Media item in the item editor
- **THEN** the header names the item and shows Open, and its Details tab edits that Media id
