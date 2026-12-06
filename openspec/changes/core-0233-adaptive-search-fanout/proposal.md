# Reclaim cross-plane search quota adaptively

## Ticket

CORE-233

## Why

CORE-189 bounds each search phase to 5,000 candidates, but a static equal split
can under-fill a page when most visible catalog planes are sparse. Sequential
per-plane SQL also makes latency grow directly with the visible plane count.

## What changes

- Query only already-authorized, unsealed catalog planes with a bounded worker
  pool and one cancellable context.
- Reclaim unused quota in deterministic rounds while preserving the 5,000-row
  global candidate ceiling.
- Apply the same policy to operator actor/studio/category/entity prefixes,
  Entity FTS/fuzzy search, indexed and fuzzy media titles, and searchable
  plugin-defined media fields.
- Add skewed-plane integration coverage and actual SQLite benchmarks spanning
  the public catalog, multiple readable Encrypted Library databases, sealed
  Libraries that must not be queried, the eight-worker fanout, and cancellation.

## Degradation contract

When all visible planes remain dense, Core admits at most the first 5,000
candidates under each phase's stable SQL ordering. Pagination and ranking are
deterministic within that bounded candidate set. Core never widens the budget,
probes a hidden or sealed plane, or trades authorization for page fullness.

## Dependency

This change is stacked on CORE-189 / PR #190 and must not merge first.
