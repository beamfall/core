## 1. Implementation

- [x] 1.1 Derive, store, backfill and serve the grid.
- [x] 1.2 Budget grid-consistent guesses per Device under a per-Profile cap.
- [x] 1.3 Charge grid-consistent reveal PIN guesses to the same budgets.
- [x] 1.4 Say who can set a Restrictions PIN when an Admin Session is missing.
- [x] 1.5 Publish wire contract 3.58.0.

## 2. Verification

- [x] 2.1 Store tests: stability, independent positions, change, backfill, per-Device budget, cap, rotation.
- [x] 2.2 GraphQL test: null before a grid, read, unauthenticated refusal, budget across sessions.
