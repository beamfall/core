## ADDED Requirements

### Requirement: Entity-kind browse omits Entities whose Media the ceiling hides

`libraryEntities` SHALL NOT send an Entity that reaches Media, linked to it or to a child
Entity, when the caller's certification ceiling hides all of them from browse. Such an Entity SHALL
be absent from every `total`, `items` and `letters`, and from other cards' parents and child counts.

#### Scenario: Managed Profile browses Places

- **WHEN** a managed Profile lists Places and every photo of one place is above its ceiling
- **THEN** that place is in neither the kind total, the page, nor the letter index

#### Scenario: Paging a restricted list

- **WHEN** a managed Profile pages through an Entity kind with hidden-only Entities omitted
- **THEN** `total` counts only the Entities it receives, and the last page ends at that total

#### Scenario: Grant or Locked ceiling

- **WHEN** the caller holds an AccessGrant on the hidden Media, or the ceiling is Locked
- **THEN** the Entity is listed, as browse lists its Media

#### Scenario: Entity with no Media

- **WHEN** an Entity reaches no Media at all
- **THEN** it is listed for a managed Profile as before

### Requirement: Other Entity reads omit Entities whose Media the ceiling hides

Entity search, the Entity detail read, related Entities, shared-neighbor matches, the operator
name picker and the `entity-items` layout source SHALL NOT send an Entity whose own Media, and the
Media of Entities linked to it, are all hidden from the caller by the certification ceiling.

#### Scenario: Managed Profile searches or opens a hidden place

- **WHEN** a managed Profile searches for, opens or sees the home Places grid of a hidden-only place
- **THEN** the place is absent from search and the grid, and its detail reads as not found

#### Scenario: Hidden Entity as a neighbor

- **WHEN** a hidden-only Entity is related to, or shared by, Entities the caller can see
- **THEN** it is listed neither in their related groups nor as a shared-neighbor match or link

### Requirement: Entity reach spans descendants and card links skip hidden-only Entities

An Entity's reached Media SHALL include its descendants' Media through up to four relation hops,
and card credits and container links of visible cards SHALL NOT name a hidden-only Entity.

#### Scenario: Ancestor of hidden-only Entities

- **WHEN** an Entity has no Media of its own and its descendants' Media are all hidden
- **THEN** a managed Profile is sent neither the Entity in browse nor its detail

#### Scenario: Visible card linking a hidden-only Entity

- **WHEN** a visible card links to an Entity whose reached Media are all hidden
- **THEN** that Entity is named neither in the card's credits nor as its container
