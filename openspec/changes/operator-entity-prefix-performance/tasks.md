## 1. Library-scoped index and query

- [x] 1.1 Add the partial covering index to shared and encrypted catalogs
- [x] 1.2 Seek one bounded page per visible Library and merge the global result page
- [x] 1.3 Preserve prefix escaping, SQLite-NOCASE ordering, cancellation and cross-plane duplicates

## 2. Regression and performance evidence

- [x] 2.1 Pin the Library + kind + title range query plan with no temporary sort
- [x] 2.2 Cover a large matching prefix in an invisible Library and interleaved visible pages
- [ ] 2.3 Run the focused hidden-volume benchmark and record its base/head evidence
- [x] 2.4 Run strict OpenSpec validation
- [ ] 2.5 Run the canonical Core gate after the shared gate lane is available
