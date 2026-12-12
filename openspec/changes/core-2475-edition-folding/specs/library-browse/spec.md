## ADDED Requirements

### Requirement: Library browse lists one card per edition group

`libraryItems` and the `all-items` Source SHALL list one card per `edition-of` group: among
the visible members that pass the browse's filters and text, the one that is not itself an
edition, else the lowest Media ID. Filters and text SHALL run before the fold, so a group
shows when any cut matches. Mute SHALL run after it: a muted representative hides its
group. `total`, facets and letters SHALL count cards.

#### Scenario: Parent and two editions

- **WHEN** a library holds a parent P and editions A and B of P
- **THEN** browse lists P and not A or B, and `total` counts one item for the group

#### Scenario: Hidden parent

- **WHEN** a certification ceiling hides P while A and B stay visible
- **THEN** browse lists whichever of A and B has the lower Media ID

#### Scenario: Muted representative

- **WHEN** the Profile mutes P
- **THEN** browse lists none of P, A or B

#### Scenario: Only an edition matches

- **WHEN** a text search or field filter matches edition A and not P
- **THEN** browse lists A as the group's card
