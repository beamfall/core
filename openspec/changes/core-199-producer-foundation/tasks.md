## 1. Platform contract

- [x] 1.1 Specify capability-scoped staging, bounded durable jobs, lifecycle transitions, authorization recheck, verified atomic publication, cleanup, quota and confinement requirements for CORE-199.
- [x] 1.2 Add the store-neutral producer foundation types and narrow consumer-owned seams.

## 2. Validation and lifecycle

- [x] 2.1 Validate every durable record against fixed host ceilings without logging or persisting bearer capabilities.
- [x] 2.2 Implement closed staged-object and producer-job transition helpers.
- [x] 2.3 Implement domain-separated 256-bit capability generation/fingerprinting and constant-time ownership checks.
- [x] 2.4 Bind worker results to non-secret job/intent/binding digests while retaining the destination bearer entirely server-side.
- [x] 2.5 Implement stable commit keys, sink-status reconciliation, authorization fencing and distinct publication audit outcomes.
- [x] 2.6 Implement streaming size/digest verification before fenced, audit-first atomic publication.
- [x] 2.7 Define fenced idempotent byte/object/job quota reservation values and transitions.

## 3. Verification

- [x] 3.1 Cover cross-owner and cross-domain capabilities, expiry, traversal/URL-shaped metadata, resource/checkpoint bounds and secrecy, input rereads, invalid transitions, replay/lost responses, revocation races, audit/sink failure, short/long/digest-mismatched streams, quota fencing, and successful publication.
- [ ] 3.2 Run `openspec validate --all --strict` and focused package tests when the shared validation lane is available.
- [ ] 3.3 Run Corvint affected selection and the canonical gate before landing.
- [ ] 3.4 Archive the OpenSpec change only after landing.
