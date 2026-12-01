## 1. Store

- [x] 1.1 Catalog migration 0158 and encrypted-library migration 0024: `owner_profile_id`, `cover_media_id`
- [x] 1.2 `ViewerProfileID` on `LibraryFilter`; owner check in every filtered Collection read
- [x] 1.3 `CollectionsForProfile`, private create, cover set/clear; store tests

## 2. GraphQL

- [x] 2.1 `private` and `coverMediaID` on `Collection`; `createCollection(private)`, `updateCollection(coverMediaID)`
- [x] 2.2 In-handler authority: household needs a manager Device, private needs its owner
- [x] 2.3 Privacy tests: other Profile cannot list, read or mutate; hidden Media never surfaces
- [x] 2.4 Regenerate wire goldens (no contract publish)

## 3. Web viewer

- [x] 3.1 Create defaults to private; list separates mine from household
- [x] 3.2 "Use as cover" and cover-first collage; photo grid for image Libraries
- [x] 3.3 Strings, focused tests and type check
