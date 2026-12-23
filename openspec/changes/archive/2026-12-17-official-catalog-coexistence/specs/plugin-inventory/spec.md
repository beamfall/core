## ADDED Requirements

### Requirement: Compatible official entity declarations
Core SHALL allow trusted first-party registry bundles with distinct IDs to share an entity kind when their archetypes, ordering sources, orphan policies and overlapping field types and sensitivity agree and they are standalone bundles. Previously admitted owners SHALL retain their kind declarations when an SDK change prevents loading them. It SHALL reject conflicting archetypes, collisions with executable or untrusted owners, duplicate IDs and invalid extension relationships.

#### Scenario: Shared official kind
- **WHEN** two compatible official packages declare the same kind and archetype
- **THEN** both can be staged, applied, restarted and updated together

#### Scenario: Other owners
- **WHEN** a sideloaded or third-party package claims a kind held by a first-party package in either staging order
- **THEN** validation rejects the combination without replacing the last good inventory

#### Scenario: Conflicting field update
- **WHEN** an update changes a shared field to a type that disagrees with another owner
- **THEN** Core rejects it before staging and retains the last good inventory
