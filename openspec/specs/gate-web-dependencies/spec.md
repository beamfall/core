# gate-web-dependencies Specification

## Purpose

The core gate's web steps depend on an installed copy of the web app's locked npm packages. This capability makes the gate install those packages from the lockfile, or reuse a matching install, before the first web step runs, and keeps a shared install from being replaced through a symlink.

## Requirements

### Requirement: Locked web dependencies before the first web consumer

Before any gate step imports the web app's packages, the gate SHALL ensure
`internal/web/app/node_modules` matches `package-lock.json`. A matching install SHALL be reused
without running npm. Otherwise the gate SHALL install with `npm ci` and SHALL fail unless the
result then matches. The gate SHALL NOT edit `package-lock.json` and SHALL fail when it is
missing.

#### Scenario: Clean checkout

- **WHEN** the gate runs in a checkout with no `node_modules`
- **THEN** it installs the locked dependencies before the first web consumer runs

#### Scenario: Warm install

- **WHEN** every locked package is installed at its locked version
- **THEN** the install is reused and npm does not run

#### Scenario: Stale or missing package

- **WHEN** a locked package is missing, its directory is gone, or its version differs
- **THEN** the gate reinstalls with `npm ci`, and fails if the install still differs

### Requirement: A shared install is never replaced through a symlink

When `node_modules` is a symlink, the gate SHALL reuse it only if it matches the lockfile, and
SHALL fail without modifying it when it is stale or dangling.

#### Scenario: Stale shared install

- **WHEN** `node_modules` links to a shared install that differs from the lockfile
- **THEN** the gate fails and names the difference, and the shared install is unchanged
