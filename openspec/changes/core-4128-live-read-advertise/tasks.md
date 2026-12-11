## 1. Contract

- [x] 1.1 Record the feature-wiring and projection requirements before the code

## 2. Runtime

- [x] 2.1 Advertise `live-read-v1` from the composition's wiring, never from a plugin ID
- [x] 2.2 Add the `liveLibraries` projection with its visibility, provider and store-sensitivity checks
- [x] 2.3 Publish `client-core-wire` 3.27.0 and regenerate the wire goldens

## 3. Verification

- [x] 3.1 Assert the feature in the end-to-end proof and its absence without a live provider
- [x] 3.2 Cover hidden, ungranted, certification-hidden, store-sensitive, unserved, unwired and
  unauthenticated cases with negative tests
- [x] 3.3 Point the live store-policy gate at the production tuner composition and update its selftest
- [x] 3.4 Run gofmt, vet, golangci-lint, the focused Go suites and `openspec validate --strict`
