## ADDED Requirements

### Requirement: An absent sibling checkout is not a ratchet regression

When a surface's unticketed cells exceed its `maxUnticketed` ceiling and a scan root that would
credit that surface is absent, `featurecheck -ratchet` SHALL fail with a missing-sibling-checkout
error that names the absent root, and SHALL NOT report a coverage ratchet regression for that
surface.

#### Scenario: Core-only checkout

- **WHEN** `../beamfall-web` is absent and web cells that only it proves look unticketed
- **THEN** the ratchet fails under `missing sibling checkout (not a ratchet regression)` naming
  `../beamfall-web`

#### Scenario: Sibling present

- **WHEN** every scan root for a surface is present and its unticketed cells exceed the ceiling
- **THEN** the ratchet fails as a regression, with or without `-allow-missing-repos`

### Requirement: Core-only gates can waive absent sibling checkouts

With `-allow-missing-repos`, `featurecheck -ratchet` SHALL report a surface over its
`maxUnticketed` ceiling with an absent scan root as skipped and SHALL NOT fail for that ceiling.
The gate SHALL pass that flag only for `ALLOW_MISSING_NATIVE_REPOS=1` and SHALL refuse that
setting in release mode.

#### Scenario: Clean-checkout canary

- **WHEN** the gate runs with `ALLOW_MISSING_NATIVE_REPOS=1` outside release mode and
  `../beamfall-web` is absent
- **THEN** the ratchet prints `RATCHET skip web` for the unticketed ceiling and passes

#### Scenario: Release mode

- **WHEN** the gate runs with `ALLOW_MISSING_NATIVE_REPOS=1` in release mode
- **THEN** the ratchet step fails before scanning

## MODIFIED Requirements

### Requirement: Coverage inputs are diagnosed before the web smoke

The gate SHALL run the feature-coverage ratchet before the web UI E2E smoke. When the ratchet
fails while required scan roots are absent, `featurecheck` SHALL name the absent roots. Coverage
ceilings SHALL NOT be relaxed for absent roots, except that `-allow-missing-repos`, which the gate
passes only for `ALLOW_MISSING_NATIVE_REPOS=1` outside release mode, skips the `maxUnticketed`
ceiling of a surface whose sibling root is absent.

#### Scenario: Missing sibling checkouts

- **WHEN** the gate runs without the sibling client checkouts and without
  `ALLOW_MISSING_NATIVE_REPOS=1`
- **THEN** the ratchet fails before the web smoke starts and names the absent scan roots

### Requirement: Decision and ticket ratchet

The coverage ratchet SHALL accept per-surface `maxUndecided` and `maxUnticketed` ceilings, and
`featurecheck -ratchet` SHALL fail when a surface's undecided cells, or its planned, unproven
cells with no ticket on an assessable surface, exceed the ceiling, except that with
`-allow-missing-repos` an exceeded `maxUnticketed` ceiling on a surface whose sibling root is
absent is skipped. The ceilings SHALL be refused for `server`.

#### Scenario: New feature leaves surfaces undecided

- **WHEN** a feature is added without deciding a surface whose undecided count is at its ceiling
- **THEN** the ratchet fails for that surface

#### Scenario: Gap listing

- **WHEN** `featurecheck -gaps` runs
- **THEN** it lists every unticketed planned cell, grouped by surface and area
