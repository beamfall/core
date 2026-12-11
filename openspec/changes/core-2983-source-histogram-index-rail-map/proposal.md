# Source and Section vocabulary: date-histogram, index-rail, and map

Ticket: CORE-2983 (`queue:core:main`), ratified in ADR-0245 (core-private) (amending ADR-0003, ADR-0014, and ADR-0043).

## Why

Large media libraries need fast chronological jumping and optional geographic clustering without
introducing domain-specific Core types or plugin rendering code. Existing Core Sources provide
flat paginated feeds (`all-items`) with no date-bucket counts or seek cursors, existing Sections
carry no index-rail hint, and the `map` Source has no declared coordinate-field parameters or
clustering contract.

Adding three domain-agnostic primitives — the `date-histogram` Source, the `indexRail` Section
hint, and the geo-cluster `map` Source — lets any domain plugin declare chronological scrubbing
(photos by `capture-date`, music by `release-date`, films by `release-date` or `air-date`) and
offline spatial clustering (`latField`/`lonField`) purely as data against Core's fixed
vocabularies.

## What Changes

- **Source vocabulary (`date-histogram`):** adds `"date-histogram"` to Core's fixed Source kinds
  with `dateField` (required `Type: "date"` Media field), `granularity` (`year|month|day`, default
  `month`), and `order` (`desc|asc`, default `desc`). Buckets are `{key, offset, count}` on the UTC
  calendar, non-empty only, and a `seek` key returns the read's start `offset`. CORE-2984 already
  ships this on `libraryItems` (`sort: "field:<name>"`, `dateBucket`, `seek`, `dates`, `offset`).
- **Section hint (`indexRail`):** adds an optional declarative `IndexRail` hint on `grid` and
  `list` Sections (mode `"date-histogram"`, paired `source`, optional `groupHeaders`), registered
  as rendering capability `"section-index-rail"`. Older clients ignore the hint and render the
  underlying `grid` or `list` normally.
- **Source vocabulary (`map`):** adds `"map"` to Core's fixed Source kinds with required
  `Type: "number"` `latField` and `lonField` parameters, deterministic viewport/zoom server-side
  clustering (`sourceMapClusters`), zero-geo suppression, and zero network egress.

## Non-goals

- The `date-histogram` Source kind and `indexRail` declarations in the plugin SDK (CORE-2984 shipped the browse read; the declarations remain).
- Web and tvOS timeline scrubber UI (tracked in CORE-2985).
- Store/GraphQL implementation of `map` clustering and offline basemap (tracked in CORE-2994,
  post-1.0).
- Plugin query strings, domain-specific GraphQL types, external geocoding, or remote map tiles.

## Failure modes

- Invalid bundle declarations (unknown/non-`date` `dateField`, invalid `granularity` or `order`,
  `indexRail` on non-`grid`/`list` Sections, unknown/non-`number` `latField`/`lonField`) fail
  closed at plugin load so broken Layouts never reach clients.
- Unrevealed, restricted, hidden, or trashed Media leaking into bucket counts, offsets, seeks,
  or map clusters: prevented by applying Profile/Library/Reveal/Restrictions/certification filters
  before aggregation and suppressing `map` when zero visible geotagged items exist.
- Clients that do not yet recognize `indexRail` failing to render the Section: prevented by
  treating `indexRail` as an optional hint on standard `grid`/`list` Sections.

## Acceptance evidence

- ADR-0245 ratified with reciprocal edges on ADR-0003, ADR-0014, and ADR-0043.
- `openspec validate --all --strict` passes cleanly on this change.
- Vocabulary-firewall compliance demonstrated across `photos` (`capture-date`), `music`
  (`release-date`), and `filmtv` (`release-date`, `air-date`).

## Rollback

Revert this OpenSpec change directory and the ADR-0245 ratification commit before any downstream
implementation ticket (CORE-2984, CORE-2985, CORE-2994) lands. No schema or runtime state is
modified by this specification change.
