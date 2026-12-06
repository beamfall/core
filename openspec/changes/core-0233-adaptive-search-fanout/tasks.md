## 1. Contract

- [x] Specify adaptive reclamation, authorization ordering, cancellation, and hard-budget degradation.

## 2. Implementation

- [x] Add deterministic bounded-concurrency fanout with cancellation.
- [x] Reclaim sparse-plane quota without exceeding 5,000 admitted candidates.
- [x] Apply fanout to Entity/operator, title, and custom-field searches.

## 3. Verification

- [x] Cover skewed partitions, cancellation, concurrency, and hard candidate bounds.
- [x] Add real SQLite public/readable-encrypted/sealed actor/studio/category/entity/title/custom-field
  benchmarks with eight-worker fanout and cancellation.
- [ ] Run focused race tests, benchmark evidence, strict OpenSpec validation, and hosted draft checks.
