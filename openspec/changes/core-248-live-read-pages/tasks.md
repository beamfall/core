# Tasks (CORE-248)

## 1. Contract first

- [x] 1.1 Specify page ordering, cursor scope/expiry/invalidation, validators and compatibility
- [ ] 1.2 Add Graph nested-schema arguments/shapes and regenerate committed schema/wire artifacts
- [x] 1.3 Document client use, restart behavior, resource bounds and legacy migration window

## 2. Bounded store reads

- [x] 2.1 Add lineup generation, keyset order index and page read with visibility/lock annotation
- [x] 2.2 Add one-query indexed visible-window schedule page with source-id/policy/keyset predicates
- [x] 2.3 Add store tests for ordering, mutation, hidden/locked rows and cancellation

## 3. Graph page contract

- [x] 3.1 Add bounded authenticated-encrypted expiring cursors scoped to Profile/Library/query/sort/generation
- [x] 3.2 Add scoped freshness versions and `ifVersion` not-modified responses
- [x] 3.3 Enforce scalar/item/id/byte/accumulation limits and mapping cancellation
- [x] 3.4 Preserve bounded legacy reads without changing their response shape
- [x] 3.5 Add hostile graph tests for cursor forgery/replay/expiry/staleness and policy leakage

## 4. Performance and regression evidence

- [x] 4.1 Benchmark a 5,000-source first page and a large visible-window guide page
- [ ] 4.2 Run focused tests, race, vet, OpenSpec strict validation and affected/full gates
- [ ] 4.3 Re-run unrelated actor/studio/category/general-search coverage and review benchmark deltas
- [ ] 4.4 Independent review, draft PR and client follow-up coordination

## 5. After landing

- [ ] 5.1 Archive this OpenSpec change and complete CORE-248 after client migrations are tracked
