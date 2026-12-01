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
- [ ] 3.3 Covering index and 100k-item measurement
- [ ] 3.4 Web use of `seek` for a typed or shared date
