# Library Automation Contract v0

Ticket: CORE-4258 (`queue:core:main`).

## Why

ADR-0159 §2 names a Library Automation Contract: a documented, read-only subset of `/v1` that
request tools and library automation use to ask what the library already holds. CORE-1698 added
the first piece, a Media lookup by external identifier. Two questions are still unanswerable on
`/v1`. Automation that knows a file by its path on the server cannot find the Media that file
belongs to. A request tool that knows a container by a provider identifier (a series, an album)
cannot learn whether the library holds it in full, in part or not at all, because that identifier
is carried by the scraper match of each member Media rather than by any one Media. Trashed Media
must read as unavailable, since server-side trash ships on and a trashed item is not playable.

## What Changes

- New `GET /v1/lookup/path?path=` (`lookupMediaByPath`, `read-catalog`) returns the visible Media
  that own a present file at that absolute server path, at most 20, in the
  `GET /v1/media?scheme=&value=` shape.
- New `GET /v1/availability` (`getAvailability`, `read-catalog`) takes either `scheme` and `value`
  or `mediaID`. It answers `available`, `partial` or `unavailable` with `present` and `known`
  counts and the present Media (at most 50). An identifier matches Media that carry it as an
  external identifier and Media whose metadata match came from a plugin scraper whose by-ID
  lookup scheme is that scheme, the same mapping the compatibility catalog uses for container
  provider identifiers. `known` counts matched Media in Libraries the caller can see, trashed
  ones included; `present` counts the untrashed ones. Purged Media are gone and count in neither.
- No new API scope: both routes use `read-catalog` and accept a scoped key or an enrolled device
  Session, like the other catalog reads.
- The scraper-to-scheme mapping is factored out of the compatibility interop builder so the
  compatibility catalog and `/v1` derive it in one place.
- A producer-owned golden request/response corpus in `internal/conformance/testdata/` pins the
  profile, regenerated with `BEAMFALL_UPDATE_GOLDEN=1`.
- `docs/api/library-automation.md` documents the profile and starts its changelog; the OpenAPI
  spec and generated references gain both routes.
- The client-core-wire contract is published as minor version 3.35.0 (additive), once for the whole stack.

## Out of scope

- Acquisition of any kind, and any client for an external download manager (ADR-0159 §1).
- Counts of members the library has never imported: core knows only the Media it holds, so a
  container with missing members reads `available` when every held member is present. Request
  tools compare `present` with their own upstream member counts.
- Per-group (for example per-season) counts, and file-presence checks in the availability query.
- An index on scraper candidate identifiers; v0 reads the provenance table per request.
