## 1. Contract

- [x] 1.1 Define the bucket, account/server authority and offline owner-store trust boundaries.
- [x] 1.2 Define canonical receipt fields, parser bounds, key identity/epoch binding and downgrade rules.
- [x] 1.3 Define normal, retry and explicit historical restore behavior without wall-clock trust.
- [x] 1.4 Document rotation, export/import, state deletion, transaction ordering and denial-of-service limits.

## 2. Core foundation

- [ ] 2.1 Implement bounded canonical BFR1 marshal/parse and proof verification seam.
- [ ] 2.2 Implement envelope binding and monotonic restore authorization.
- [ ] 2.3 Define the external compare-and-advance high-water store contract.
- [ ] 2.4 Add adversarial parser, proof, replay, equivocation, downgrade, rotation and historical-mode tests.

## 3. Consumer coordination (merge blockers)

- [ ] 3.1 Cloud/account: choose and operate the closed receipt proof policy and monotonic account/server store.
- [ ] 3.2 Backup producer: atomically order object publication and trusted generation advancement.
- [ ] 3.3 Core/installer: persist owner high-water state outside the restored data directory with bounded storage.
- [ ] 3.4 Recovery UX: export/import trusted receipts and trust roots; require explicit historical/offline intent.
- [ ] 3.5 Restore consumers: hash the exact stored envelope, authorize before plaintext publication and advance only after durable success.

## 4. Verification

- [ ] 4.1 Run focused package tests, race tests, affected/preflight and full gates.
- [ ] 4.2 Publish cross-repository deterministic vectors before enabling default restore enforcement.

