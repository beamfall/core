## ADDED Requirements

### Requirement: Pack generation per owner

Core SHALL keep one random pack generation per Profile owner ID in the catalog database. The
deletion that removes an owner's Offline Pack rows SHALL replace the generation in the same catalog
transaction. Deleting the Profile SHALL remove its generation, and a missing generation SHALL match
no expected generation.

#### Scenario: A deletion replaces the generation

- **WHEN** an owner's My Data is deleted
- **THEN** `offlineOwner` and the `deleteMyEngagement` answer carry a new `packGeneration`

#### Scenario: A build for a deleted Profile is listed for no Profile

- **WHEN** a build is admitted for a Profile and the Profile is deleted before it seals
- **THEN** the seal is refused and no Profile lists the pack

### Requirement: Create names the generation and a client key

`createOfflinePack` SHALL accept optional `clientKey` and `expectedPackGeneration`. An expected
generation that is not the owner's current one SHALL answer `PACK_GENERATION_MISMATCH` and build
nothing. A keyed create SHALL record its building row before its job is queued. The same
`clientKey` on the same Profile and Device SHALL return that Device's building row, and a different
`clientKey` SHALL start its own build.

#### Scenario: A create under an old generation is refused

- **WHEN** a create names a generation that a deletion replaced
- **THEN** it answers `PACK_GENERATION_MISMATCH`, lists nothing and queues no job

#### Scenario: A repeated create joins its build

- **WHEN** a create repeats the `clientKey` of a building row on the same Device
- **THEN** it answers that row and starts no second build

#### Scenario: Another client key starts its own build

- **WHEN** a create sends a `clientKey` no building row on the Device has
- **THEN** it starts a new build listed with that key

### Requirement: Builds seal only under the current generation

A build SHALL record the generation it was admitted under. Its seal and its restart SHALL require
that generation to be current; otherwise the build SHALL end and write nothing.

#### Scenario: A build admitted before a deletion seals nothing

- **WHEN** a build is admitted, the owner's data is deleted, and the build's job runs
- **THEN** no pack is sealed and nothing is listed

### Requirement: Pack list carries Device and client key

Every `offlinePacks` entry, sealed or building or failed, SHALL carry `deviceID` and `clientKey`,
and building and failed builds SHALL be listed from the create that admitted them.

#### Scenario: A keyed build is listed from create

- **WHEN** a keyed create commits
- **THEN** `offlinePacks` lists the building row with its `deviceID` and `clientKey`

### Requirement: Pack list carries its pack generation

`offlinePackList` SHALL answer the `offlinePacks` entries as `items` together with the owner's
`packGeneration`, both read in one catalog transaction, so a deletion of the owner's packs never
lands between the generation and the rows. The generation SHALL be present when `items` is empty.

#### Scenario: The list answers the generation of its own snapshot

- **WHEN** a deletion of the owner's packs is started after the list has read the generation and
  before it has read the rows
- **THEN** the list answers the old generation with the rows that belonged to it, and the deletion
  commits after the list's transaction

#### Scenario: An empty list after a deletion carries the new generation

- **WHEN** a deletion has removed the owner's packs
- **THEN** `offlinePackList` answers no items and the new `packGeneration`, and a create naming it
  is accepted

### Requirement: Typed revoke answers

Revoking an already revoked or expired pack SHALL change nothing. Revoking a pack or build the
caller does not have SHALL answer `OFFLINE_PACK_NOT_FOUND`.

#### Scenario: A second revoke changes nothing

- **WHEN** a revoked pack is revoked again
- **THEN** the answer equals the first revoke's answer

#### Scenario: An unknown pack answers the typed reason

- **WHEN** a revoke names a pack the caller does not have
- **THEN** it answers `OFFLINE_PACK_NOT_FOUND`

### Requirement: Session protocol 3

Sessions issued by a binary with this change SHALL report `protocol` 3.

#### Scenario: The issue answer is at protocol 3

- **WHEN** a Device session is issued
- **THEN** its answer carries `protocol: 3`
