## 1. Server

- [x] 1.1 Pin plugin-audiobook v0.1.31 and plugin-sdk v0.7.14; rendering vocabulary 1.3.0
- [x] 1.2 Split the resolve step out of `scrape.Engine.LookupByID` as `ResolveID`
- [x] 1.3 Resolve a carried provider ID through any declaring scraper of the class
- [x] 1.4 Serve a bundle that implies no class from its first searchable scraper
- [x] 1.5 Register the audiobook scorer and the sidecar and tag provider IDs

## 2. Tests

- [x] 2.1 Scan tests through the registered hooks: clear and unclear matches, ISBN and ASIN from tag, sidecar and folder
- [x] 2.2 Pipeline tests: resolving scraper, item NFO, hint order, bundle without classes

## 3. Close

- [ ] 3.1 `openspec validate --all --strict`, then archive the change
- [ ] 3.2 `make gate`
