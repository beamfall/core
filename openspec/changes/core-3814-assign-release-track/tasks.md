## 1. Scrape engine

- [x] 1.1 `{parent}` variable in lookup templates; refuse a lookup that names it without a parent
- [x] 1.2 Ordinal and parent substitution in field and artwork map paths
- [x] 1.3 Partial-date child row years
- [x] 1.4 Entity map path `$` takes the root as one element
- [x] 1.5 Automatic identification skips `{parent}` scrapers

## 2. Fix Match and store

- [x] 2.1 `media_operator_ordinal.parent_key` (catalog and encrypted library migrations), insert, read, export
- [x] 2.2 `fixMatch` / `fixMatchPreview` `parentKey` validation against the child listing
- [x] 2.3 Stored parent used by later lookups
- [x] 2.4 Lock the scraper's one-cardinality Media relations after a parent-keyed apply

## 3. With plugin-sdk v0.7.7

- [x] 3.1 Grouped child listings and row detail strings
- [x] 3.2 `EntityMap.KindRelations` hydration
- [x] 3.3 Wire 3.42.0: `ChildRow.detail`, `parentKey`
- [x] 3.4 Web Assign panel sends `parentKey` and shows detail strings

## 4. Gate and archive

- [ ] 4.1 Core gate on the landing head
- [ ] 4.2 `openspec archive core-3814-assign-release-track`
