## ADDED Requirements

### Requirement: Lookups can carry the chosen parent row

The scrape engine SHALL substitute `{parent}` in lookup templates with the stored parent key,
escaped for its URL position. A lookup whose template names `{parent}` with no valid parent SHALL
fail without fetching. Automatic identification SHALL skip a scraper whose lookup templates name
`{parent}`.

#### Scenario: A lookup without a parent

- **WHEN** a lookup template names `{parent}` and the Media has no parent key
- **THEN** the lookup fails and makes no request

### Requirement: Map paths carry the ordinal and parent

Field and artwork map paths, for the lookup and the per-item lookup, SHALL substitute `{sequence}`,
`{index}` and `{parent}`. A path naming an unknown value SHALL be unresolved.

#### Scenario: A field selected by the track ordinal

- **WHEN** a field map path is `media[position={sequence}].title` and the Media's sequence is `3`
- **THEN** the field takes the title of the element whose `position` is 3

### Requirement: Child rows read partial dates

A child row's year SHALL accept a plain year, an RFC 822 or RFC 3339 date, or a partial date
`YYYY-MM` or `YYYY-MM-DD`.

#### Scenario: A release date with a month

- **WHEN** a child row's year path holds `1997-05`
- **THEN** the row's year is 1997

### Requirement: An entity map can take the document root

An entity map whose path is `$` SHALL treat the document root as one element.

#### Scenario: The lookup document is the entity

- **WHEN** an entity map's path is `$` and the document root is an object
- **THEN** the map hydrates one Entity from the root
