## ADDED Requirements

### Requirement: Library browse lists one card per edition group

`libraryItems` and the `all-items` Source SHALL list one card per `edition-of` group:
the visible member that is not itself an edition, else the lowest visible Media ID, as the
Related rail chooses it. Visibility for that choice is the browse's own (Library, reveal,
certification, trash and extras). The fold SHALL run before Mute, filters, facets, sort and
paging, so `total`, facets and the letter index count cards. A muted representative SHALL
hide its group without another edition standing in.

#### Scenario: Parent and two editions

- **WHEN** a library holds a parent P and editions A and B of P
- **THEN** browse lists P and not A or B, and `total` counts one item for the group

#### Scenario: Hidden parent

- **WHEN** a certification ceiling hides P while A and B stay visible
- **THEN** browse lists whichever of A and B has the lower Media ID

#### Scenario: Muted representative

- **WHEN** the Profile mutes P
- **THEN** browse lists none of P, A or B
