## ADDED Requirements

### Requirement: An owner can share a private Collection read-only

The owner Profile of a private Collection SHALL be able to share it with other enabled,
non-Player Profiles of the household and with shared screens. A grantee SHALL be able to list
the Collection and read its members and cover, filtered by the grantee's own Library access,
Reveal and Sealed visibility, and SHALL NOT be able to rename, trash, restore, change members,
order, cover or shares. Only the owner SHALL read or change the share set.

#### Scenario: Grantee reads a shared album

- **WHEN** Profile A shares a private Collection with Profile B
- **THEN** Profile B lists it marked `sharedWithMe` with A as owner, and reads its members

#### Scenario: Grantee tries to edit

- **WHEN** Profile B renames the Collection, adds Media, reads or changes its shares
- **THEN** the request is refused as `collection is shared read-only` and nothing is written

#### Scenario: Owner shares with an unknown or Player Profile

- **WHEN** the owner names a Profile that does not exist, is disabled or is a Player Profile
- **THEN** the request is refused as `unknown profile` and the share set is unchanged

### Requirement: A Profile without a share learns nothing

A private Collection SHALL NOT appear in the Collection list, Source feed, Station seed, cover
or Collection read of a Profile that is neither its owner nor a grantee, and every mutation
naming it SHALL fail exactly as an unknown Collection id does.

#### Scenario: Stranger reads and mutates

- **WHEN** Profile C, with no share, lists Collections, reads the `collection` Source, reads the
  shares or edits Profile A's private Collection
- **THEN** the Collection is absent from every list and every request fails as `unknown collection`

### Requirement: Grants and revokes apply immediately

Visibility SHALL be decided from the stored share set on every request, so a grant SHALL be
visible on the grantee's next read and a revoke SHALL hide the Collection on the next read.

#### Scenario: Revoke

- **WHEN** the owner removes Profile B from the share set
- **THEN** Profile B's next list or Source read no longer returns the Collection or its members

### Requirement: Shared screens need the Ambient share

A player-bound scope or an Ambient queue read SHALL see a private Collection only when its
owner enabled the Ambient share, whatever Profile the screen runs as, and SHALL NOT read or
change a share set.

#### Scenario: Ambient display without the Ambient share

- **WHEN** an Ambient queue or a player-bound Device reads a private Collection whose owner did
  not enable the Ambient share
- **THEN** the Collection and its members are not returned
