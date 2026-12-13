## MODIFIED Requirements

### Requirement: Opted-in Entity Media rails fold edition groups

The `entity-media` Source SHALL fold edition groups for rail reads passing
`excludeEditionGroupOf` and for any non-container Entity, returning one visible, non-trashed
representative per group before limit and offset: a visible parent, else the lowest visible
Media ID. At least one visible member SHALL carry the queried credit; the representative
SHALL not depend on it.

#### Scenario: Visible parent

- **WHEN** a rail passes `excludeEditionGroupOf` and a visible parent or its editions carry a person credit
- **THEN** the Source returns only the parent card for that group

#### Scenario: Hidden parent

- **WHEN** a rail passes `excludeEditionGroupOf` and the parent is hidden but two editions are visible
- **THEN** the Source returns only the visible edition with the lowest Media ID

#### Scenario: Different credits on sibling editions

- **WHEN** rails pass `excludeEditionGroupOf` and a hidden parent's visible editions carry different category credits
- **THEN** each credit Source returns the same visible group representative

#### Scenario: Paged groups

- **WHEN** a rail passes `excludeEditionGroupOf` and requests successive pages of a person Source containing editions
- **THEN** limit and offset count group representatives rather than discarded editions

#### Scenario: Person page without a rail context

- **WHEN** a person page reads the `entity-media` Source or `mediaForEntity` without `excludeEditionGroupOf` and the person is credited on a parent and its editions
- **THEN** the page lists only the parent card for that group

## REMOVED Requirements

### Requirement: Plain Entity and browse reads retain their contents

**Reason**: CORE-2475 decided to fold edition groups on Library browse and person and category pages.
**Migration**: Containers and playback keep every member under "Containers and playback keep every edition"; browse folding is in library-browse.

## ADDED Requirements

### Requirement: Containers and playback keep every edition

Reads of an Entity whose kind is a registered container (the `entity-media` Source and
`mediaForEntity`) and internal `MediaForEntity` reads SHALL return every visible member,
editions included, in their existing order.

#### Scenario: Ordered playback children

- **WHEN** a playback seed reads an Entity containing a parent and its editions
- **THEN** `MediaForEntity` retains all visible children in their existing order

#### Scenario: Container Source preserves an edition child

- **WHEN** a container contains only edition E and its parent P is not in that container
- **THEN** the container's `entity-media` Source and page return E and agree with `MediaForEntity`
