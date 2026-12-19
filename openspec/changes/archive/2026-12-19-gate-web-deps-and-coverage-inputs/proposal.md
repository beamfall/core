# Locked web dependencies and coverage inputs before the Core gate smoke

Ticket: CORE-4736, `queue:core:main`.

## Why

`make gate` runs the web UI E2E runner test before gate admission. In a clean worktree with no
`internal/web/app/node_modules` it crashed minutes in with `ERR_MODULE_NOT_FOUND` for
`playwright-core`. Separately, a workspace without the sibling client checkouts passed the long
web smoke and only then failed the feature-coverage ratchet, with no hint that the cause was a
missing checkout.

## What Changes

- A new `make web-deps` step (`script/web-deps.sh`) runs before the first web consumer. It reuses
  an install that matches `package-lock.json`, otherwise runs `npm ci` (dev dependencies
  included) and checks the result again. It never edits the lockfile, refuses a missing lockfile,
  and refuses to replace a `node_modules` symlink to a shared install that is stale or dangling.
  Concurrent runs for one checkout serialize on a lock.
- Freshness is read from npm's hidden lockfile: every locked package, and every optional native
  binary for this machine that npm installed, must be present at the locked version, and
  `package.json` must agree with the lockfile root.
- The feature-coverage ratchet leaves the parallel batch and runs before the web UI E2E smoke.
  Coverage ceilings are unchanged.
- When the ratchet fails and required scan roots are absent, `featurecheck` names them.

## Impact

- Gate order: `tools/gate/gate.sh`; `tools/gate/gate_scope_test.sh` keeps the ratchet ahead of the
  smoke.
- A stale install in a shared checkout is reinstalled, replacing `node_modules` under any dev
  server running from it.
