## 1. Implementation

- [ ] 1.1 Keep and reuse prepared statements in the monitored SQLite connection, within a fixed bound.

## 2. Verification

- [ ] 2.1 Test the bound, eviction, open rows, schema changes, scripts, cancellation, errors, corruption and connection close.
- [ ] 2.2 Run the `internal/store` and `internal/scan` package tests and strict OpenSpec validation.
- [ ] 2.3 Measure scan, rescan and mixed reads with writers before and after, including memory.
- [ ] 2.4 Complete independent review.
- [ ] 2.5 Archive the OpenSpec change after landing.
