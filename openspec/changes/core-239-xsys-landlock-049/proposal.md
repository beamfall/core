# Keep Linux confinement compatible with x/sys v0.49

Ticket: CORE-239 prerequisite.

## Why

The optional Live TV provider's reviewed dependency graph selects the current
`golang.org/x/*` releases. `x/sys` v0.49 renamed the generated Go field for the
Landlock ruleset's handled filesystem access mask. Core therefore cannot take
the coherent security update until both confinement profiles use the new ABI
binding without changing the kernel policy they install.

## What Changes

- Upgrade the coherent `golang.org/x/*` dependency graph selected by MVS.
- Adapt FFmpeg and local-inference Landlock rulesets to the v0.49 binding.
- Lock the ruleset ABI size and exact access masks in tests so a generated-name
  migration cannot silently weaken confinement.
- Preserve direct and App Store build behavior.

## Non-goals

- Changing the set of filesystem operations or paths granted to media jobs.
- Enabling Live TV or adding a provider dependency in this prerequisite.
