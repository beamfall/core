## 1. Server

- [x] 1.1 `entity_favorite` table (events 0038), schema freeze bump after `make bench`
- [x] 1.2 `store.SetItemFavorite`, `ItemState.Favorite`, favorites Source over both kinds
- [x] 1.3 Profile delete, orphan prune, title-fold merge and My Data export cover Entity favourites
- [x] 1.4 `setItemFavorite` mutation and `ItemStateInfo.favorite`
- [x] 1.5 Publish client-core-wire 3.28.0 and regenerate goldens

## 2. Tests

- [x] 2.1 Store: set and clear, hidden Entity refused on set, clear and listing, player Profile
  refused, Profile delete, prune and merge
- [x] 2.2 Graph: `setItemFavorite` dispatch for both kinds and `itemState.favorite`
