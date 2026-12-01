# Web viewer Live TV guide and player

Ticket: CORE-3778 (`queue:core:main`).

## Why

ADR-0244 adds live sources to the graph (CORE-3774) and a tune endpoint (CORE-3775). The web
viewer has no way to browse a live library or watch a channel, so live libraries render as an
empty browse page.

## What Changes

- A live library (bound plugin declares the `live-source` capability) opens a Live TV area
  instead of the poster grid: an "On now" channel lineup with now/next and a time-grid guide.
- The guide reads one bounded schedule window at a time, pages earlier and later, marks the
  current time, and supports pointer and keyboard navigation with a slot detail panel.
- Withheld slots render with a generic label and no title, summary or artwork.
- Selecting an unlocked channel, or an airing slot, opens a full-screen live player at
  `/live/:libraryId/:sourceId`. The player tunes through one isolated client seam, releases the
  tune on exit, has no seek bar and offers "Go to live" when playback falls behind the edge.
- New strings live in `src/strings/live-tv.ts` for every shipped locale.

## Impact

- Web viewer only (`internal/web/app`). No wire contract, schema or server change.
- The tune seam assumes the playback-info flow until CORE-3775 publishes its endpoint.
