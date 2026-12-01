## ADDED Requirements

### Requirement: Library browse sorts by a plugin-declared Media sort

The `libraryItems` read SHALL accept `sort: "field:<name>"` naming a Media sort the Library's
plugin declares, and SHALL order the result by each of the sort's fields in turn, ignoring case,
then by title, all in the requested direction. At each field an item without a value SHALL sort
after the items that have one in both directions; items with no value for any field SHALL sort last
by title.

#### Scenario: Disc order

- **WHEN** a client reads a karaoke Library with `sort: "field:disc-order"`, where the plugin declares
  Disc order over brand, disc-id and track
- **THEN** songs order by label, then disc, then track, and a song with no track on its disc comes
  after that disc's numbered tracks

### Requirement: A Media sort read is refused unless the plugin declares it

A name the Library's plugin declares neither as a Sortable field nor as a Media sort, or a Media
sort whose field is not a Sortable text field of the plugin, SHALL be refused. On an accepted read
the `letters` SHALL index the items with a value for the sort's first field.

#### Scenario: Undeclared sort refused

- **WHEN** a client sorts by `field:<name>` where the plugin declares no field or Media sort of
  that name
- **THEN** the read is refused

#### Scenario: Letters on the first field

- **WHEN** a client reads Disc order
- **THEN** `letters` report where each label initial starts, and songs with no label open no letter
