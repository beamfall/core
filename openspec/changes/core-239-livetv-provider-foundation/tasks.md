## 1. Specification

- [x] Define distribution gating, opaque secret configuration and egress reuse.

## 2. Implementation

- [x] Add the direct-only bundle/builder composition and exact plugin dependency.
- [x] Materialize per-Library provider factories from secret bytes and the safe document fetcher.
- [x] Add synthetic end-to-end and App Store dependency-closure tests.

## 3. Verification

- [x] Run strict OpenSpec and focused direct/App Store/race tests.
- [ ] Run affected and full repository gates.
- [x] Consume the reviewed public `plugin-livetv` v0.0.4 release.
- [ ] Keep the PR draft until the remaining policy and end-to-end integration blockers are resolved.
