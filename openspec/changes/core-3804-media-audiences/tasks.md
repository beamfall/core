## 1. Before code

- [x] 1.1 ADR-0256 accepted; this change matches its final decisions
- [ ] 1.2 List every read path and byte route, and mark which ones know only Libraries
- [ ] 1.3 Measure browse and search on a large Library and record the time budget here
- [ ] 1.4 Add a regression test that an older schema limit refuses a newer catalog, in both planes

## 2. Hide

- [ ] 2.1 Append-only migrations in both catalog planes for audiences, Access Groups and the effective audience per Media
- [ ] 2.2 Keep the effective audience current in the transaction that changes a rule or a membership
- [ ] 2.3 Apply it in the shared visibility predicate, failing closed
- [ ] 2.4 Extend the CORE-3802 leak test with an excluded viewer on every path, both planes
- [ ] 2.5 Conformance check: no store query reads Media outside the shared predicate
- [ ] 2.6 Carry the rule on every departure, split, merge (Media and containers) and purge with rescan; joining never admits without an admin; hold new Media until grouped; race tests

## 3. Admit

- [ ] 3.1 Move each path from 1.2 to "allowed Library or admitted Media"
- [ ] 3.2 Leak test: an admitted viewer without the Library, with no Library name or count disclosed
- [ ] 3.3 Tokens, open streams, party, queue, shared screens, Player Profiles and Offline Packs
- [ ] 3.4 Circle guest coverage through `circle-viewer`

## 4. Manage

- [ ] 4.1 Admin queries and mutations with preview and audit; regenerate wire goldens
- [ ] 4.2 "Who can see this", Access Groups and "Shared with you" on the web, English and French
- [ ] 4.3 Notify people who gain access, and nobody who loses it
- [ ] 4.4 Personal Hidden mark with Reveal, refused for managed and Player Profiles; leak test with a
  Hidden item on every path, both planes

## 5. Finish

- [ ] 5.1 Compare browse and search time with the budget in 1.3
- [ ] 5.2 Add the terms to `CONTEXT.md`, correct "Library-level only" in `docs/glossary/product-distinctions.md`, and add the owner guide under `docs/`
- [ ] 5.3 `openspec validate --all --strict`
- [ ] 5.4 `make gate` on the landing head, run by the landing owner
- [ ] 5.5 `openspec archive core-3804-media-audiences` after landing
