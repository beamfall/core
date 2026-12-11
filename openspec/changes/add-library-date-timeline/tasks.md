## 1. Server

- [x] 1.1 Store: order by a plugin date field, undated last, UTC year/month/day buckets, seek
- [x] 1.2 Graph: `field:<date>` sort for Sortable non-Sensitive date fields, `dateBucket`, `seek`,
      `dates` and `offset` in the response
- [x] 1.3 Go tests for ordering, buckets, seek and argument validation; bundle conformance for the
      photos and music date fields
- [x] 1.4 Regenerate the wire goldens (no wire version published)

## 2. Web

- [x] 2.1 "Timeline" sort, offered only where the plugin has a date field; photos opens on it
- [x] 2.2 Date rail: year labels, month density, current month, drag bubble, slider keys
- [x] 2.3 Cramped viewports: "Dates" sheet of years
- [x] 2.4 Strings in `strings/library-timeline.ts` for en, fr, de, es and pt
- [x] 2.5 vitest for the timeline helpers, the rail and the browse page

## 3. Follow-ups (not in this change)

- [ ] 3.1 tvOS Timeline scrubber (beamfall-apple)
- [ ] 3.2 Photos plugin "Timeline first" home layout
- [x] 3.3a 100k-item measurement: `BenchmarkLibraryBrowseDateHistogram100k` (first page and a
      month seek). On an M2 Max it answers in about 390 to 740 ms, over the 150 ms budget: the
      browse loads, scans and sorts every candidate in Go
- [x] 3.3b Meet the 150 ms budget: date order, histogram and page in SQL, with a covering index
      (catalog 0178, encrypted-library 0033). About 70 ms on the Mac at low load. A browse with a
      text, entity, field, year, quality, rating or watch filter, or a Profile with mutes, stays
      on the Go path
- [ ] 3.4 Web use of `seek` for a typed or shared date
