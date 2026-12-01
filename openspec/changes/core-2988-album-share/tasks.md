## 1. Store

- [x] 1.1 Catalog migration 0159 and encrypted-library migration 0025: `collection_share`
- [x] 1.2 `SharedScreen` on `LibraryFilter`; share-aware visibility in every Collection read
- [x] 1.3 `CollectionSharesFor`, `SetCollectionShares`, read-only grantee edits; evacuation group
- [x] 1.4 Store tests: grantee reads, stranger sees nothing on any path, revoke is immediate, shared screens need the Ambient grant

## 2. GraphQL

- [x] 2.1 `collectionShares`, `setCollectionShares`; `sharedWithMe`, `ownerProfileID` on `Collection`
- [x] 2.2 Owner-only edits; grantee refusal `collection is shared read-only`; shared screens cannot manage shares
- [x] 2.3 API tests: a Profile without a share cannot list, read items or shares; grant and revoke apply at once
- [x] 2.4 Regenerate wire goldens (no contract publish)

## 3. Web viewer

- [x] 3.1 Share sheet on the Collection page for the owner of a private Collection
- [x] 3.2 "Shared with you" section naming the owner; read-only Collection page for grantees
- [x] 3.3 Strings in every shipped locale; vitest for the touched pages and client
