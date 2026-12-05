## 1. Platform contract

- [x] 1.1 Specify capability-scoped staging, bounded durable jobs, lifecycle transitions, authorization recheck, verified atomic publication, cleanup, quota and confinement requirements for CORE-199.
- [ ] 1.2 Add the store-neutral producer foundation types and narrow consumer-owned seams.

## 2. Validation and lifecycle

- [ ] 2.1 Validate every durable record against fixed host ceilings without logging or persisting bearer capabilities.
- [ ] 2.2 Implement closed staged-object and producer-job transition helpers.
- [ ] 2.3 Implement capability generation/fingerprinting and constant-time ownership checks.
- [ ] 2.4 Implement streaming size/digest verification before authorization-checked, audit-first atomic publication.

## 3. Verification

- [ ] 3.1 Cover cross-owner capabilities, expiry, traversal/URL-shaped metadata, resource/checkpoint bounds, invalid transitions, replay, revoked authorization, audit/sink failure, short/long/digest-mismatched streams, and successful publication.
- [ ] 3.2 Run `openspec validate --all --strict` and focused package tests when the shared validation lane is available.
- [ ] 3.3 Run Corvint affected selection and the canonical gate before landing.
- [ ] 3.4 Archive the OpenSpec change only after landing.
