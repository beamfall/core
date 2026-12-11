## 1. Web viewer

- [x] Add live graph reads and an isolated tune client seam.
- [x] Add the lineup, bounded time-grid guide and slot detail to live libraries.
- [x] Add the full-screen live player route with Go to live and tune release.
- [x] Localize the Live TV strings in en, fr, de, es and pt.

## 2. Verify

- [x] Vitest for guide math, tune seam, graph reads, lineup, guide and player.
- [x] Align the tune seam with the CORE-3775 playback-info reasons (`live-tune-limit`, `live-source-unavailable`).
- [x] Playwright spec against a fixture server (`e2e/live-tv.viewer.spec.ts`, viewer project).
