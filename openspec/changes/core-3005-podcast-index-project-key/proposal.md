# Ship a Beamfall Podcast Index key in release builds

Ticket: CORE-3005 (`queue:core:main`). Owner decision 2026-11-21 amending ADR-0238 §2.5.

## Why

Podcast Index search, trending and categories work only when an operator registers their own key
and secret, so almost no server uses the richer directory. AntennaPod and KDE Kasts ship a project
key; official Beamfall builds should too, while keeping the key out of git and letting an operator
use their own.

## What Changes

- `script/release.sh` adds `PI_KEY` and `PI_SECRET`, read from the release secure store, to the
  bundled credential pairs injected through `internal/app.BundledCredentials`. A build without them
  bundles no key and sends no Podcast Index request.
- The feed directory searcher resolves the Podcast Index key and secret as one pair: an operator
  pair in the 0600 secrets directory overrides the bundled pair, and an operator who saved only one
  half never gets it signed with the bundled other half.
- A 401 or 403 from Podcast Index parks that pair until a different one is saved; a 429 parks it
  for an hour. While parked, search, trending and categories use the keyless iTunes directory, and
  the Manager's plugin page shows a degraded `directory-podcast-index` status row.
- Podcast Index calls keep spending the per-server feed request budget.

## Impact

- Code: `cmd/beamfall` (feed searcher), `internal/app` (credential pairing), `internal/graph`
  (optional `FeedDirectoryNoticer`), `internal/scrape` (`ErrDocumentUnauthorized`),
  `script/release.sh`.
- No wire change: the notice reuses the existing plugin status row shape.
- Prerequisite (owner, manual): register the Beamfall account at api.podcastindex.org and store
  the key and secret in the release secure store.
