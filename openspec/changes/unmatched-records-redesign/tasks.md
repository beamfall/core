## Tasks

- [x] Server: `UnmatchedItemInfo.libraryID` (graph schema, store read, generated types; the wire contract lists `unmatchedQueue` by tier only, so no contract doc changes)
- [x] Library filter and named rescan target
- [x] Hide-all rename with the nothing-is-deleted note at the button
- [x] Group panel: reason, best candidate, Match all N, other candidates, disclosures
- [x] Progress bar, result summary, failure list
- [x] Full-height list: search, sort, reason filters with counts
- [x] Multi-select bulk match and hide
- [x] j/k/x/Enter keyboard navigation
- [x] Preview before Match all (a confirmation with count and target precedes every bulk write; the full preview stays one click away)
- [x] Strings in every catalog locale (en, fr-CA required)
- [x] Unit tests; existing Playwright specs for the page pass
- [x] Visual baselines at desktop and mobile widths (`e2e/unmatched-records.console.spec.ts` against a seeded queue; goldens under `e2e/goldens/console/`)
