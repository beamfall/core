# Podcast Index with per-operator keys

Ticket: CORE-3005 (`queue:core:main`). Owner decision 2026-12-11 supersedes the 2026-11-21 shared
release key (ADR-0238 section 2.5 amendment): Podcast Index terms of service v1.1 section 4.2.1
forbid embedding a developer key in open-source software.

## Why

Podcast Index search, trending and categories need a key. Each operator registers their own at
api.podcastindex.org; no Beamfall build ships one.

## What Changes

- `script/release.sh` injects no Podcast Index key or secret, and bundled credentials naming the
  podcast-index refs are ignored (CORE-4266).
- Only the operator's pair in the 0600 secrets directory resolves; a lone half resolves nothing.
- A 401 or 403 from Podcast Index parks that pair until a different one is saved; a 429 parks it
  for an hour. While parked, search, trending and categories use the keyless iTunes directory, and
  the Manager's plugin page shows a degraded `directory-podcast-index` status row.
- Podcast Index calls keep spending the per-server feed request budget.

## Impact

- Code: `cmd/beamfall` (feed searcher), `internal/app` (credential pairing), `internal/graph`
  (optional `FeedDirectoryNoticer`), `internal/scrape` (`ErrDocumentUnauthorized`),
  `script/release.sh`.
- No wire change: the notice reuses the existing plugin status row shape.
- Header-bounded caching and Retry-After back-off need the plugin's `ResponseDoer` (plugin-podcasts
  after ca9571c); core pins v0.1.21, so that waits on an owner-tagged plugin release.
