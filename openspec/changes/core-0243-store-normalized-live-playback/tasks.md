## 1. Policy contract

- [x] 1.1 Record the owner decision as an ADR-0050/ADR-0244 implementation amendment
- [x] 1.2 Reserve the generic, fail-closed `live-read-v1` server feature without advertising it
- [x] 1.3 Separate host-owned normalized playback from provider/plugin admission

## 2. Ledger and conformance

- [x] 2.1 Add validated distribution-channel semantics to the feature ledger
- [x] 2.2 Correct the Live TV row and document its store-safe scope
- [x] 2.3 Add cross-repository assertions for ledger, capability, bundle, build and client filters
- [x] 2.4 Add negative tests proving drift fails closed

## 3. Validation

- [x] 3.1 Run focused feature-ledger and policy-conformance tests
- [x] 3.2 Validate this OpenSpec change strictly
- [x] 3.3 Run the Core documentation and focused conformance gates
- [x] 3.4 Self-review the diff and open a draft PR linked to CORE-243

## 4. Follow-up client work

- [ ] 4.1 Apple: implement the generic host-owned surface without weakening plugin filters
- [ ] 4.2 Android: implement the generic host-owned surface without weakening plugin filters
- [x] 4.3 Core: implement and end-to-end test normalized Live Source tune/proxy delivery, then
      advertise `live-read-v1` (CORE-3775 live tuner; advertised from the wiring by CORE-4128)
- [x] 4.4 Define provider-neutral visible-live-Library discovery without weakening plugin filters
      (`liveLibraries`, wire 3.27.0, CORE-4128)
- [ ] 4.5 Consume `live-read-v1` in clients before exposing the host-owned surface
