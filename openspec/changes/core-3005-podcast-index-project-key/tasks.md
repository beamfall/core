## 1. Build

- [x] 1.1 Remove the `PI_KEY`/`PI_SECRET` injection from `script/release.sh` (CORE-4266)
- [x] 1.2 Resolve the Podcast Index pair from the operator's secrets only; ignore bundled refs
- [x] 1.3 Park a pair the index refused (401/403) or rate-limited (429) and fall back to iTunes
- [x] 1.4 Report a parked pair as a degraded plugin status row in the Manager

## 2. Verify

- [x] 2.1 Unit tests: no operator key resolves no pair; bundled refs ignored; no mixed pair
- [x] 2.2 Unit tests: 401 parks until a new pair, 429 parks for the cooldown, notice carries no key
- [x] 2.3 Unit test: `FetchDocumentLimited` classifies 401/403 and 429
- [ ] 2.4 Core implements `ResponseDoer` once plugin-podcasts is tagged past ca9571c (owner-gated)
