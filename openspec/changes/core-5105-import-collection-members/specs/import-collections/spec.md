## ADDED Requirements

### Requirement: Static collections are imported by name and position

An import that includes the collections category SHALL create one Collection for each static
collection name a mapped source user reports, holding the matched members ordered by their source
position. Members that share a position SHALL keep the order the source lists them in. A Media the
source lists more than once in a collection SHALL be one member, at the first position it states.

#### Scenario: Several source users report the same collection

- **WHEN** two mapped source users report the same three memberships of one collection
- **THEN** one Collection with three members is created and three items are counted as matched

#### Scenario: An unmapped source user

- **WHEN** an unmapped and a mapped source user report the same membership
- **THEN** the membership is imported, and the unmapped user's items are reported as skipped

#### Scenario: Members in several Libraries

- **WHEN** an import with no target Library matches one collection's members in two Libraries
- **THEN** each Library gets a Collection of that name with its own members

#### Scenario: Members in an unlocked Encrypted Library

- **WHEN** some members match Media in an unlocked Encrypted Library
- **THEN** that Library gets the Collection with those members, and the import completes

#### Scenario: An unmatched member

- **WHEN** one member matches no Media
- **THEN** it is queued as Unmatched and the Collection is created with the other members

#### Scenario: Dry run

- **WHEN** the run is a dry run
- **THEN** the memberships are reported and no Collection is written

### Requirement: Importing a static collection again is additive

Importing a static collection again SHALL reuse the Collection the first import created, SHALL add
only the members it lacks, at the end, and SHALL NOT rename it, reorder it, remove members or restore it
from the trash. Collections of one importer with the same name in the same Library SHALL be one
Collection, wherever the source was read from. An imported Collection SHALL be a household Collection,
visible to every Profile with its Library.

#### Scenario: The same source imported twice

- **WHEN** the same source is imported a second time
- **THEN** no Collection or membership is added or changed

#### Scenario: A second source with the same name

- **WHEN** the same importer reads another source that has a collection of the same name
- **THEN** its members are added to the existing Collection

#### Scenario: A Collection in the trash

- **WHEN** a source is imported again and its Collection is in the trash
- **THEN** the Collection stays in the trash and the import report says so
