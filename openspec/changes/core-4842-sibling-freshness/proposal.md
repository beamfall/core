# Gate scan roots: siblings at GitHub main, and the commit each root credited from

Ticket: CORE-4842 (queue:core:main).

## Why

The feature-coverage ratchet credits cells from the sibling client checkouts beside core. Those
shared checkouts are often days behind GitHub main (on 2026-12-19 the shared `beamfall-web` was at
1b1acd96 while GitHub main was at de451916), so a gate could pass or fail on code that is not on
main. The workspace's `make gate-fresh` sets `BEAMFALL_SIBLINGS_ROOT` to a fresh layout, but
`featurecheck` ignored it and the gate log did not say which commit each root was read at.

## What Changes

- **`featurecheck` honours `BEAMFALL_SIBLINGS_ROOT`.** Sibling scan roots (`../beamfall-*`)
  resolve under that directory when it is set; core's own roots are unchanged.
- **The gate log names the commit of each scan root.** Before scanning, `featurecheck` writes
  `featurecheck: scan root <dir> at <sha>` to stderr for every sibling root present.
- **`make sibling-freshness`** (`featurecheck -siblings-fresh`) refuses when a present sibling's
  HEAD differs from its GitHub main, naming the repository, directory, head and main. With
  `BEAMFALL_SIBLINGS_MATCH=contains` a merge-train layout passes when its HEAD contains GitHub main.
  An unreachable remote or a root that is not a checkout is an error (exit 2), not a pass.
  `BEAMFALL_SIBLINGS_REMOTE_PREFIX` overrides `git@github.com:beamfall/` for tests and mirrors.
- **`tools/gate/gate-entry.sh` runs it before taking the gate slot**, after the consumer-pin check,
  so preflight refuses stale siblings too.

## Non-goals

- Refreshing the shared checkouts. `script/refresh-siblings.sh` or the workspace's
  `fresh-siblings.sh` layout does that; this change only refuses to gate against stale ones.
- Absent siblings. They are still skipped, as before.
