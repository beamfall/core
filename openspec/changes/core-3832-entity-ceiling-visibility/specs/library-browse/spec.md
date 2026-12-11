## ADDED Requirements

### Requirement: Entity-kind browse hides Entities whose reached Media a ceiling hides

The `libraryEntities` read SHALL leave out, under a browse certification ceiling, every Entity
that reaches Media (its own, or a child kind's linked Entity's) when none of it passes the
ceiling: from the totals, the page, the letters, parent bylines and child counts. The ceiling
SHALL be the Media browse's, AccessGrants and Locked ceilings included.

#### Scenario: A place whose photos are all above the ceiling

- **WHEN** a managed Profile's ceiling hides every Media linked to a place
- **THEN** the place is absent from the totals, the page and the letters

#### Scenario: A box reached only through a hidden lid

- **WHEN** a box has no Media of its own and its one lid holds only Media above the ceiling
- **THEN** the box is absent from the totals and the page

#### Scenario: A hidden parent and a hidden child

- **WHEN** a listed Entity names a parent whose only Media is above the ceiling and has a child
  whose Media are all above it
- **THEN** its parents omit that parent and its child count omits that child

#### Scenario: Granted Media

- **WHEN** the Profile holds an AccessGrant on the hidden Media, or the ceiling is Locked
- **THEN** every Entity is listed and totalled as for an unrestricted Profile

#### Scenario: An Entity that reaches no Media

- **WHEN** an Entity links no Media and no child with Media, under a ceiling
- **THEN** it is listed and totalled as before

### Requirement: Entity reads beyond the list hide the same Entities

Under the same ceiling, the single-Entity reads (`entity` detail and the reads scoped to one
Entity, such as its Media, its Media search and its relations), entity search and an Entity's
related groups SHALL treat an Entity the `libraryEntities` read leaves out as missing.

#### Scenario: Detail, search and related groups of a hidden place

- **WHEN** a managed Profile's ceiling hides every Media a place reaches
- **THEN** looking the place up answers as for an unknown Entity, entity search does not match
  it, and no related group names it
- **AND** an Entity with one visible Media is still found, matched and named
