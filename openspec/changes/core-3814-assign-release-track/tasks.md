## 1. Scrape engine

- [ ] 1.1 `{parent}` variable in lookup templates; refuse a lookup that names it without a parent
- [ ] 1.2 Ordinal and parent substitution in field and artwork map paths
- [ ] 1.3 Partial-date child row years
- [ ] 1.4 Entity map path `$` takes the root as one element
- [ ] 1.5 Automatic identification skips `{parent}` scrapers

## 2. Fix Match and store

- [ ] 2.1 `media_operator_ordinal.parent_key` (catalog and encrypted library migrations), insert, read, export
- [ ] 2.2 `fixMatch` / `fixMatchPreview` `parentKey` validation against the child listing
- [ ] 2.3 Stored parent used by later lookups
- [ ] 2.4 Lock the scraper's one-cardinality Media relations after a parent-keyed apply

## 3. With plugin-sdk v0.7.7

- [ ] 3.1 Grouped child listings and row detail strings
- [ ] 3.2 `EntityMap.KindRelations` hydration
- [ ] 3.3 Wire 3.27.0: `ChildRow.detail`, `parentKey`
- [ ] 3.4 Web Assign panel sends `parentKey` and shows detail strings

## 4. Gate and archive

- [ ] 4.1 Core gate on the landing head
- [ ] 4.2 `openspec archive core-3814-assign-release-track`
