# Coverage ratchet: an absent sibling checkout is not a regression

Ticket: CORE-4787 (queue:core:main). Issue: beamfall/core#297 (clean-checkout canary).

## Why

The web surface is credited from Core's own `internal/web/app` tests and from the sibling
`../beamfall-web` checkout. When the sibling is absent, web stays assessable through Core's root,
so cells that only `beamfall-web` proves look planned, unproven and unticketed. On 2026-12-20 the
clean-checkout canary, which clones Core alone with `ALLOW_MISSING_NATIVE_REPOS=1`, failed with
`web unticketed=3 above ratchet maxUnticketed=0`, and gates run from nested worktrees failed the
same way. The canary's documented contract is that absent client repos are reported as SKIP while
release mode refuses the waiver.

## What Changes

- **A distinct missing-sibling failure.** When a surface is over its `maxUnticketed` ceiling and a
  non-credit-only scan root for it is absent, `featurecheck -ratchet` fails under
  `missing sibling checkout (not a ratchet regression)`, naming the absent root, instead of
  reporting a ratchet regression.
- **`-allow-missing-repos`.** With `-ratchet`, that case is printed as
  `RATCHET skip <surface>: ...` and does not fail. Other ceilings still apply.
- **The gate passes the waiver** for `ALLOW_MISSING_NATIVE_REPOS=1` and refuses that setting in
  release mode, as the Makefile's native-repo checks already do. It prints a warning when the
  waiver applies, because it can also hide a real unticketed regression on that surface.
- **Cross-repo wire conformance waives only the absent workspace.** With
  `ALLOW_MISSING_NATIVE_REPOS=1` and no workspace registry to find, `make crossrepo-conformance`
  prints `SKIP crossrepo-conformance: ...` instead of failing: a core-only checkout cannot hold the
  private workspace registry. Release mode refuses the waiver, and a registry that is found is
  still checked.
- **The DRM/EME check, secret-scan and cross-repo pin selftests start strict**, so the waiver the canary exports
  does not break their missing-repo and store-release assertions.

## Non-goals

- Changing which roots credit which surface, or making Core's own web tests prove more cells.
- `make coverage-ratchet`, `script/seeded-red-canary.sh` and release mode keep the strict
  behaviour; only the missing-sibling message changes for them.
