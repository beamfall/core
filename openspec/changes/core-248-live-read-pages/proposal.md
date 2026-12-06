# Bounded Live Source lineup and guide pages

Ticket: CORE-248 (`beamfall/core#248`).

## Why

The existing `liveSources` field materializes an entire owner lineup and its now/next guide in
one response. A valid 5,000-source Library can therefore impose a large database scan, JSON
allocation and UI checkpoint before a slower client can render its first row. The existing
`liveSchedule` field bounds item count, but it has no continuation or freshness token and reads
the full matching guide before applying its limit.

Clients need one provider-neutral contract that returns the visible part of a lineup or guide in
small, deterministic pages. Paging must preserve the caller's Profile and Library policy, fail
closed when data or authorization changes, and never put provider configuration into a token or
response.

## What Changes

- Add `liveSourcePage`, a keyset-paged lineup read ordered by stored lineup position and Media id.
  It returns sources, an explicit `truncated` flag, an opaque `nextCursor`, and a scoped freshness
  `version` that may be supplied as `ifVersion` to avoid retransmitting an unchanged page.
- Add `liveSchedulePage`, a keyset-paged guide read ordered by slot start and Live Source Media id.
  It requires the existing bounded time window and accepts a bounded set of visible
  `liveSourceIDs`, so a virtualized guide fetches only rows on screen without per-source reads.
- Bind authenticated-encrypted, expiring cursors to the read kind, Library, Profile authorization scope,
  query/window/source set, sort, snapshot generation and accumulated item budget. Forged,
  cross-scope, expired or stale cursors are refused with a restart-safe client error.
- Push item limits and keysets into SQLite with a lineup order index and a disk-conscious replacement
  of the existing guide-order index, fetch one look-ahead row for honest truncation, and
  cap request scalars, source ids, returned items, estimated response bytes and total accumulation.
  Database reads and mapping honor request cancellation.
- Keep `liveSources` and `liveSchedule` during a documented compatibility window. They remain
  bounded legacy reads while clients move to the page fields; no new client may depend on full
  lineup materialization.
- Keep provider keys, locators, origin addresses, headers and credentials server-internal.

## Non-goals

- Provider refresh, tune resolution, DVR or timeshift.
- Client virtualization implementations tracked in the related client tickets.
- Store-policy, distribution or Free-tier decisions; pagination does not encode entitlement.

## Failure modes

- A bad, expired, cross-Profile, cross-Library or stale cursor returns one generic restart error
  and no partial data.
- A matching `ifVersion` returns `notModified: true`, the current version and no items; a policy
  change changes the scoped version rather than reusing an authorization-stale result.
- A response that reaches its byte or item budget stops at the last complete item, reports
  truncation and continues from that item without a duplicate.
- An invisible Library is indistinguishable from an unknown Library. Hidden sources are absent;
  locked sources stay marked and their guide rows retain the existing withholding rules.

## Acceptance evidence

- Store and graph tests cover deterministic continuation, mutation invalidation, duplicates,
  forged/cross-scope/expired cursors, request bounds, cancellation, hidden and locked data, byte
  truncation and conditional freshness.
- Benchmarks exercise a 5,000-source lineup and a large visible-window guide page and report
  bounded allocations and first-page latency.
- Existing actor, studio, category and general search tests remain unchanged and pass.

## Rollback

Remove the two additive page fields and their store page methods. The legacy reads and stored
lineup data remain intact. The two additive indexes may remain harmlessly or be dropped in a later
append-only migration; no client-owned state is added.
