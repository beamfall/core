## 1. Contract

- [x] Specify scoped issuance, immutable lookup and revocation semantics.
- [x] Specify connected-socket identity proof and Core-owned route policy.
- [x] Specify resource bounds and the plaintext tuner fail-closed rule.

## 2. Foundation

- [x] Implement unguessable scoped binding issuance, lookup and revocation.
- [x] Implement a pinned opener with peer verification before request bytes.
- [x] Enforce route/header, cancellation, timeout, byte and concurrency bounds.
- [x] Add hostile race, rebinding, scope, replay, route and slow-stream tests.

## 3. Validation

- [x] Run focused and race tests for the binding/opener package.
- [ ] Run Corvint affected tests and Core preflight gates.
- [x] Keep tuner activation dormant and request independent security review.

## 4. Activation blockers

- [x] Implement an encrypted, non-backup store with immutable cross-process CAS snapshots.
- [ ] Compose registry mutations with durable store CAS and startup recovery as one lifecycle.
- [ ] Bind store generations to a server-local monotonic anchor or document the accepted physical
  rollback threat before activation.
- [ ] Compose server/plugin/Library/device removal hooks and an operator enrollment surface.
- [ ] Supply a production identity verifier, prove cancellation conformance, and independently
  review it before enabling any connector.

