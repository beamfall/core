# Release feature gate: 1.0 progress report, JSON output, release ratchet and cut target

Ticket: CORE-3592 (`queue:core:main`), the tooling half of the owner's per-release feature gate.
Builds on CORE-2609 (the `release:` block and `featurecheck -release`) and ADR-0237.

## Why

`featurecheck -release 1.0` answers one question: is every 1.0 cell proven. It exits 1 and lists the
unproven cells, so it cannot show progress per device, say which gaps have a ticket, or stop 1.0
cells from silently falling back. The owner wants to watch 1.0 feature completeness per surface and
to be told when it regresses, without making the everyday gate fail for work that is merely unfinished.

## What Changes

- `featurecheck -release X.Y -report` prints, per surface, the cells targeted at the release, how
  many are proven, missing with a ticket and missing without one, then lists the missing cells by
  surface and area with their tickets. It exits 0 for unproven cells. Without `-report` the strict
  `-release` exit is unchanged.
- `featurecheck -release X.Y -json` writes the same data as a stable JSON document (schema version,
  release, generated timestamp, per-surface totals, one record per cell) for a tracker page. It also
  exits 0 for unproven cells.
- The coverage ratchet file (`testing/feature-coverage-ratchet.json`) gains an optional `release`
  section: the release version and, per surface, a floor of proven cells (`minProven`) and a ceiling
  on missing cells with no ticket (`maxUnticketedMissing`). The existing gate step reads the file, so
  its command line is unchanged. It fails only when a floor drops or a ceiling rises.
- `featurecheck -release X.Y -record-release-ratchet FILE` rewrites that section from the measured
  counts. It runs only on request, and refuses to record while a surface that carries release cells
  has an absent target root.
- `make release-progress RELEASE=X.Y` writes the JSON to `.cache/release-progress/` (gitignored) and
  prints the text report. `make release-feature-gate RELEASE=X.Y` runs the strict check, and
  `make release-ratchet-record RELEASE=X.Y` re-records the floor. Neither strict nor record target is
  part of `make gate`.

## Non-goals

- Choosing which features ship in 1.0 (CORE-2612) or crediting proofs per surface (CORE-2610).
- The tracker page and the manifest clients read (CORE-2614); the JSON here is its input.
- Changing the existing `make release-gate`, which runs the release evidence suite from the nightly
  workflow. The strict feature check is `release-feature-gate` to avoid that name.

## Failure modes

- `-report`, `-json` and `-record-release-ratchet` without `-release` exit 2.
- A release section with a malformed version, a negative number, a surface that is `server` or not a
  registry target fails the ratchet. A surface with release cells and no entry gets floor 0 and
  ceiling 0, so a new surface or ticket removal has to be recorded explicitly.
- A surface whose target root is absent is skipped entirely, floor and ceiling, because its proven
  count cannot be assessed; recording refuses while such a surface has release cells.
- Recording lowers a floor or raises a ceiling as readily as it raises one; the diff is the review.

## Acceptance evidence

- `go test ./cmd/featurecheck/...` covers report counts, the JSON schema, the floor and ceiling and
  the strict exit.
- The gate manifest test still pins the unchanged feature-coverage step command.

## Rollback

Revert the commit. Remove the `release` key from the ratchet file to disable the release ratchet
alone.
