## ADDED Requirements

### Requirement: A carried provider ID identifies through any scraper that resolves it

Before search, automatic identification SHALL try provider IDs from sidecars, embedded tags and file
names in that order. For each ID it SHALL use a scraper of the item's class declaring that provider
and apply a match through that scraper under its own record ID. An unresolved ID SHALL lead to the
next ID, then search. If the search scraper looks up individual items, a scraper without per-item
lookup SHALL NOT replace it.

#### Scenario: An external ID names another scraper's record

- **WHEN** an item's embedded tags carry an ID that a scraper resolves to its own record ID
- **THEN** that record's metadata is applied through that scraper, its record ID is stored as the
  match, and no search runs

#### Scenario: Sidecar before tags

- **WHEN** a sidecar and the embedded tags carry different IDs and both resolve
- **THEN** the record the sidecar names is applied

#### Scenario: An unknown ID

- **WHEN** no scraper resolves the ID
- **THEN** the item is searched for by title

#### Scenario: An NFO beside a numbered item

- **WHEN** an NFO beside an item numbered in a sequence carries an ID
- **THEN** only the scraper the search would use may look it up

#### Scenario: A scraper that knows only containers

- **WHEN** an item carries an ID of a scraper with no per-item lookup, and the scraper the search would
  use has one
- **THEN** the ID is not looked up and the item is searched for by title

### Requirement: A bundle that implies no class still identifies automatically

When none of a plugin's scrapers implies a media class, automatic identification SHALL search the
first available searchable scraper whatever class the parser gives the item.

#### Scenario: A single-class plugin

- **WHEN** an item has a class and no scraper of its plugin implies any class
- **THEN** the plugin's first available searchable scraper is searched and its candidates are scored

### Requirement: An unclear match is left for review

Automatic identification SHALL apply a search candidate only when its score reaches the plugin's
threshold and no other record has the same score. Otherwise the item SHALL be queued as Unmatched.

#### Scenario: Same title, different creator

- **WHEN** the only candidate has the item's title and another creator
- **THEN** nothing is applied and the item is queued as Unmatched

#### Scenario: Creator unknown

- **WHEN** a plugin's items are told apart by creator and the item or the candidate names none
- **THEN** nothing is applied and the item is queued as Unmatched
