# Launch parity matrix gate and Loading-state announcement

Ticket: CORE-0682 (`queue:core:main`), members GCR-001-C (with the GCR-001-B mapping) and
GCR-039-C (state-family coverage).

## Why

The GCR-001-A launch-task inventory (LM-001…LM-031) had no machine-readable link to the web tests
that exercise each task, so a deleted or skipped Playwright test could silently drop a launch
task's evidence. Separately, the shared table Loading state rendered only `aria-hidden` skeleton
rows: a screen-reader user heard nothing while a Manage table loaded, which breaks the
state-families board §6 rule that every state is announced with its meaning.

## What Changes

- New `internal/web/app/e2e/launch-parity-matrix.json`: one row per LM task with its served
  `/web/` route, status, owner ticket for open rows, and the Playwright tests that exercise it.
- New vitest check (runs with the web unit suite inside `make gate`): every LM id is present in
  order; a closed row names at least one test; an open row names its owner ticket; every named
  test exists in its spec and is not `test.skip` or `test.fixme`. Red proofs live beside it.
- `TableSkeletonRows` adds a visually hidden `role="status"` cell with the localized "Loading..."
  string, so the Loading family is announced while placeholder rows stay hidden and unfocusable.
- New state-family a11y conformance test for the shared Empty, Error and Loading primitives.

## Non-goals

- Closing LM rows. Every row stays open (owner CORE-0682) until workflow tests prove every verb of
  its launch-complete definition; render-only tests are listed as evidence but do not close a row.
- Native surfaces (macOS, Apple TV, Android TV) a11y suites, which live in their own repos.
