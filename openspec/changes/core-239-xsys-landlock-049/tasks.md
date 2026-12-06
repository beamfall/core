## 1. Specification

- [x] Specify policy- and ABI-preserving Landlock dependency migration.

## 2. Implementation

- [x] Upgrade the coherent `golang.org/x/*` graph selected by MVS.
- [x] Adapt every Linux Landlock ruleset construction and test helper.
- [x] Add exact structure-size and handled-mask regression coverage.

## 3. Verification

- [x] Run focused direct/App Store tests and Linux confinement race tests.
- [x] Run static and vulnerability gates; manually validate the narrow OpenSpec
  change because the OpenSpec CLI is unavailable in this checkout.
