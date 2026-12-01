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
