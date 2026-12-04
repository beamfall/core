## MODIFIED Requirements

### Requirement: Managers can find and inspect relations

The server SHALL offer a visible Entity name-prefix search by kind, capped at 50 results. It SHALL
return the deterministic global SQLite-NOCASE title, Entity ID and Library ID order. The Media-side
relation read SHALL indicate operator-locked links, and SHALL flag such a link as undeclared when
the active bundle no longer declares it.

#### Scenario: A bundle drops a relation declaration

- **WHEN** a manager reads the Media's relations after the bundle drops a declaration
- **THEN** the existing locked link remains visible with the undeclared flag

## ADDED Requirements

### Requirement: Operator Entity prefix work is Library-scoped and bounded

The operator Entity prefix search SHALL seek no more than 50 matching rows per visible Library
before merging its global page. It SHALL NOT scan a title range belonging only to a Library outside
the caller's visible set.

#### Scenario: Hidden matching prefixes do not enter the seek

- **WHEN** a visible Library has an Entity matching a requested kind and title prefix
- **AND** a Library outside the caller's visible set has any number of Entities with the same prefix
- **THEN** the picker seeks and returns only the visible Library's bounded index page
- **AND** the hidden Library's title range is not scanned

#### Scenario: Visible Library pages merge globally

- **WHEN** matching Entities are distributed across multiple visible Libraries or catalog planes
- **THEN** the server reads at most 50 matches from each Library
- **AND** returns the first 50 of their deterministic global title, Entity ID and Library ID order
