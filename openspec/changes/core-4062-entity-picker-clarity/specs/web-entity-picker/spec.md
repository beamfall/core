## MODIFIED Requirements

### Requirement: Managers pick Media and containers by title

Every web Manage or Console field that identifies a Media item or an Entity SHALL offer a
search-and-pick control instead of a bare id text box. The control SHALL search by title through
the `searchResult` field as the manager types, list each match with its poster, kind and Library,
and give the page the picked item's id as soon as a match or a pasted id is chosen. A field that
accepts only Media or only Entities SHALL list only that kind.

#### Scenario: Pick by title

- **WHEN** a manager types part of a title into the field and chooses a listed match
- **THEN** the page receives that match's id and the field shows the match's title, kind and
  Library

#### Scenario: Paste an id

- **WHEN** a manager types or pastes text with no spaces and chooses "Use this ID", or presses
  Enter while no listed match is highlighted ahead of it
- **THEN** the page receives that text as the id, as the old text box did

#### Scenario: Several items

- **WHEN** a field takes several ids
- **THEN** each pick adds one removable chip, "Use these IDs" splits pasted text on commas and
  spaces, and the page receives the chips' ids in order without duplicates

## ADDED Requirements

### Requirement: The picker says how to use it and needs no separate Load action

The control's placeholder SHALL name title search, and helper text under the input, referenced by
the input's `aria-describedby`, SHALL say to pick a match or paste an id and SHALL name the id kind
the field takes (media, entity, or either). A Manage page that loads an item from a picker SHALL
load it on the pick and SHALL NOT show a separate Load button for that picker.

#### Scenario: First visit

- **WHEN** a manager opens Manage Artwork with no item loaded
- **THEN** the field's placeholder reads "Search by title", its accessible description reads
  "Pick a match, or paste a media ID and press Enter.", and no Load button is shown

#### Scenario: Load by pasted id

- **WHEN** a manager pastes a media id into the Manage Artwork field and presses Enter
- **THEN** the page loads that item's artwork candidates without any further action

#### Scenario: Marker target on Tags

- **WHEN** a manager sets the Tags assignment target type to Marker, which has no picker
- **THEN** the target field is a plain text field and the Load button is shown for it
