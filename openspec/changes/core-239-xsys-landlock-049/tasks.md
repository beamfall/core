## 1. Specification

- [x] Specify policy- and ABI-preserving Landlock dependency migration.

## 2. Implementation

- [ ] Upgrade the coherent `golang.org/x/*` graph selected by MVS.
- [ ] Adapt every Linux Landlock ruleset construction and test helper.
- [ ] Add exact structure-size and handled-mask regression coverage.

## 3. Verification

- [ ] Run focused direct/App Store tests and Linux confinement race tests.
- [ ] Run static, vulnerability and strict OpenSpec gates.
