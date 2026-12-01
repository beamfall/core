# Surface ledger: credit proofs per surface, not per repo

Ticket: CORE-2610 (`queue:core:main`).

## Why

`featurecheck` credited a `feature:<id>` marker to every target its repo serves, and counted
markers in app code as well as tests. One shared BeamfallKitTests file therefore "proved" a
feature on tvOS, iPhone, iPad and macOS at once, and the ledger overstated what each surface
proves (ADR-0213 §3). The UI-kit repos and beamfall-apple-mobile-tv were not scanned at all.

## What Changes

- Only test sources are scanned (`_test.go`, `.test.`/`.spec.` files, `*Test`/`*Tests` files,
  and files under test directories); build output directories are skipped.
- Markers may be scoped: `feature:<id>@tvos,ipad` credits only the named surfaces of the repo.
- Each Apple and Android repo maps surface directories (BeamfallTV, BeamfallMobile, app-tv,
  app-mobile, ...) to targets; a test under one credits only that surface.
- A proof that is neither scoped nor under a surface directory is shared: it does not prove a
  cell, and cells proven only by shared tests are listed as SHARED-ONLY.
- beamfall-apple-ui, beamfall-android-ui and beamfall-apple-mobile-tv are scanned. The UI kits
  credit proofs but do not on their own make a surface assessable.
- The ratchet is re-recorded with the measured drop (406 to 230 of 745 cells proven). Strict
  areas tolerate shared-only cells until the client markers are scoped.
