## ADDED Requirements

### Requirement: A manager can place an audiobook in a series at a number

The web console SHALL let an adult manager pick an existing series or create one, and set the
book's number in it, on an item in an audiobook Library. The number SHALL accept an integer or
a decimal such as 4.5, SHALL be normalised as audiobook hydration does, and SHALL be written
with a sort order of the number times 1000 so the book lists in that position on the series.

#### Scenario: A book goes in at 4.5

- **WHEN** a manager adds a book to a series with the number 4.5
- **THEN** the console writes `contains-book` with sequence "4.5" and sort order 4500

#### Scenario: A non-numeric number is refused

- **WHEN** a manager types "4b" as the number
- **THEN** the console explains the expected form and does not write

### Requirement: A manager can credit people on an audiobook

The web console SHALL let an adult manager add an author, narrator or translator credit for an
existing or new person, merging the role into any roles the person already has on the book,
and remove one role at a time. Removing a person's last role SHALL remove the credit.

#### Scenario: A narrator also becomes the author

- **WHEN** a manager adds the author role for a person already credited as narrator
- **THEN** the console writes `credited-on` with role "author,narrator"

### Requirement: A manager can combine, split and reorder a book's Parts

The web console SHALL list a book's Parts in playback order and let an adult manager reorder
them by drag or by arrow buttons and save the order, split selected Parts into a new book while
at least one Part stays, and combine other books into this one. A book SHALL NOT be combined
into itself. Each saved change SHALL offer Undo.

#### Scenario: Two folders of one book become one

- **WHEN** a manager combines a second folder's book into the first and saves a new Part order
- **THEN** the console calls `combineMedia` and then `reorderParts` naming every Part once

#### Scenario: Splitting every Part is refused

- **WHEN** a manager selects every Part
- **THEN** the split action is disabled and the console says one Part must stay
