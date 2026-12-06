## 1. Contract

- [x] Specify scoped issuance, immutable lookup and revocation semantics.
- [x] Specify connected-socket identity proof and Core-owned route policy.
- [x] Specify resource bounds and the plaintext tuner fail-closed rule.

## 2. Foundation

- [ ] Implement unguessable scoped binding issuance, lookup and revocation.
- [ ] Implement a pinned opener with peer verification before request bytes.
- [ ] Enforce route/header, cancellation, timeout, byte and concurrency bounds.
- [ ] Add hostile race, rebinding, scope, replay, route and slow-stream tests.

## 3. Validation

- [ ] Run focused and race tests for the binding/opener package.
- [ ] Run Corvint affected tests and Core preflight gates.
- [ ] Keep tuner activation dormant and request independent security review.

