## 1. Featurecheck and Registry

- [x] 1.1 Add `iphoneduo` scan attribution to `cmd/featurecheck` without inheriting `beamfall-apple` repo-level or `BeamfallMobile` credit
- [x] 1.2 Add unit tests in `cmd/featurecheck/surface_test.go` proving plain Apple markers do not credit `iphoneduo` while `@iphoneduo`, Duo test paths, and Duo simulator device-type tests do
- [x] 1.3 Add `iphoneduo` to `testing/features.yaml` (seeded from `iphone`'s `applies`/`unsupported`/`distributions`, linking CORE-1032/1035/1036/1037/1038) and `testing/feature-coverage-ratchet.json`

## 2. Other Target Enumerations and Validation

- [x] 2.1 Update or record `iphoneduo` status in `cmd/scenariocheck`, `testing/scenarios.yaml`, `tools/ui-catalog/native_evidence_check.py`, `tools/ui-catalog/apple_a11y_check.py`, `script/parity-gap-tickets.py`, and `tools/gate/live-tv-store-policy.py`
- [x] 2.2 Run focused tests (`go test ./cmd/featurecheck ./cmd/scenariocheck`, Python unit tests) and `openspec validate --all --strict`
