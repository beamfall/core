# Default manifest titles in every shipped locale

Ticket: CORE-2123 (`queue:core:main`).

## Why

The default navigation titles (Home, Ambient) and Home shelf titles (Continue Watching, Watchlist,
Recently Added, Your Most-Played) carried only `en` and `fr`, so German, Spanish and Portuguese
clients showed English or French titles.

## What changes

- Six catalog keys with de, es and pt text; the manifest renders them through `catalogTitle` into
  every shipped locale.
- The `knownLocaleMaps` allowlist is now empty.
- `manifest.golden.json`, the golden corpus and `goldens.sha256` are regenerated. Clients that
  vendor them repin on their origin/main before core's pin moves. No wire version is published.
