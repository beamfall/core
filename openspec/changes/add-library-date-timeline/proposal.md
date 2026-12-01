# Date histogram and Timeline scrubber in Library browse

Tickets: CORE-2984 (date-histogram read and index-rail Section) and CORE-2985 (Timeline scrubber,
web part), `queue:core:main`.

## Why

A photos Library is read by date, not by title. The browse read could sort by a plugin's text
field (CORE-3362) and report where each title initial starts (the letter rail), but it had no way
to order by a plugin's date field or say where each month starts, so a 40,000-photo Library had no
way to reach last summer without scrolling through everything since.

## What Changes

- `libraryItems` accepts `sort: "field:<name>"` for a plugin **date** field the plugin declares
  Sortable and not Sensitive, not only for a text field. Items order by that date (newest first on
  a descending read); items with no value sort last in both directions, ties break on title.
- On such a read the response carries `dates`: each bucket's `key`, `offset` and `count`, in browse
  order, covering the dated items. `dateBucket` picks `year`, `month` (default) or `day`; buckets
  use the UTC calendar. Any other sort reports `dates: []`.
- `seek` names a `YYYY`, `YYYY-MM` or `YYYY-MM-DD` key; the response's new `offset` field reports
  where the read starts: the first bucket the key names, otherwise the next bucket in browse order,
  otherwise the last. A read without `seek` reports the requested offset.
- A Sensitive date field is refused as a sort, since its histogram would expose the values.
- The web viewer gains a "Timeline" sort, offered only in a Library whose plugin has a date to lay
  out (photos: `capture-date`). A photos Library opens on it, newest first; that default stays out
  of the URL. Beside the grid a date rail shows year labels and month density marks placed where
  each month starts, the month on screen, and a bubble naming the month under the pointer while
  dragging. The rail is one slider: Up and Down move a month, Page Up and Page Down a year, Home
  and End to either end, Enter focuses the month's first item. Cramped viewports get a "Dates"
  button that opens a sheet of years.
- Strings are localized in en, fr, de, es and pt.

## Wire impact

New optional arguments `dateBucket` and `seek` on `libraryItems`, and new response fields `dates`
and `offset`. Additive; the goldens are regenerated, no wire version is published in this change.

## Non-goals

- The tvOS scrubber (beamfall-apple) and the photos plugin's "Timeline first" home layout.
- A plugin SDK vocabulary for date Sources and index-rail Sections: the field sort carries it.
- A covering index on `media_field_date`: the browse already ranks candidates in memory, as the
  release-date sort does; a 100k-item measurement decides whether one is needed.
- A music Timeline on the web: the server supports it through `field:release-date`.
