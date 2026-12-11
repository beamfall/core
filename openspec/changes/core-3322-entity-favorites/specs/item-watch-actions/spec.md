## ADDED Requirements

### Requirement: A Profile can favourite a Media item or an Entity

The `setItemFavorite` mutation SHALL set or clear the calling Profile's favourite for one visible
Media or Entity and SHALL return the item's state, whose `favorite` field reports it. A Media
favourite SHALL be the same favourite `setFavorite` writes. The favorites Source SHALL list both
kinds, most recently favourited first.

#### Scenario: Player Profile

- **WHEN** a player Profile calls `setItemFavorite`
- **THEN** the call is refused and nothing is written

#### Scenario: Favourite and unfavourite an album

- **WHEN** a Profile calls `setItemFavorite` with an album Entity and `favorite: true`, then with
  `favorite: false`
- **THEN** `itemState` reports `favorite: true` and the album appears in the favorites Source,
  then `favorite: false` and the album leaves it, and no other Profile's state changes

#### Scenario: Hidden Entity

- **WHEN** a restricted Profile calls `setItemFavorite` with an Entity in a Library it cannot see,
  with `favorite: true` or `favorite: false`
- **THEN** the call is refused as an unknown item and nothing is written

#### Scenario: Entity hidden after it was favourited

- **WHEN** an Entity a Profile favourited becomes hidden from that Profile
- **THEN** the favorites Source and the My Data export no longer list it, and a clear from that
  Profile is refused; it returns once the Entity is visible again

#### Scenario: Lifecycle

- **WHEN** the Profile is deleted, or the Entity leaves every catalog plane, or a title-fold merge
  folds the Entity into another
- **THEN** the favourite is erased, pruned, or carried to the surviving Entity respectively
