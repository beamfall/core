## 1. Build

- [x] 1.1 Pass the request-bound Manager write filter to `MergeApply` from all three resolvers
- [x] 1.2 Resolve live write policy and Media visibility inside the `MergeApply` write transaction

## 2. Prove

- [x] 2.1 Store test: a bound merge skips a hidden duplicate and refuses a hidden survivor
- [x] 2.2 Graph test: `mergeMedia` as a ceiling-limited Profile leaves the hidden copy live
