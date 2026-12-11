## ADDED Requirements

### Requirement: Search within a parent's related Media

The `entity-media` Source SHALL, when given a non-empty `query`, return only the context Entity's
related Media whose title, notes or searchable Media field text matches the query, under the same
visibility, reveal and certification rules as the unfiltered list.

#### Scenario: Transcript-only match

- **WHEN** a child's transcript field contains the query and its title and notes do not
- **THEN** the child is returned, and siblings and other parents' Media without a match are not

#### Scenario: Hidden parent

- **WHEN** the context Entity is missing or not visible to the caller
- **THEN** the read fails exactly as the unfiltered `entity-media` read does
