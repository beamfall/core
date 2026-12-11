## 1. Contract

- [x] 1.1 Record CORE-3775 runtime and non-disclosure requirements before implementation
- [ ] 1.2 Keep App Store dependency closure and provider acquisition filters unchanged

## 2. Runtime

- [ ] 2.1 Add playback-filtered `LiveSourceLocator` to active-provider resolution
- [ ] 2.2 Add validated non-archival live registrations to `TargetMediaProxy`
- [ ] 2.3 Enforce concurrent-tune bounds, cancellation and revocation fail-closed
- [ ] 2.4 Wire the production composition without Premium/account/cloud/relay dependencies

## 3. Verification

- [ ] 3.1 Add `TestLiveReadV1EndToEndProxiesOrigin` and wire/log/persistence non-disclosure proof
- [ ] 3.2 Cover auth, device roles, hidden Library, locked child, unknown source, revocation,
  cancellation, tune limit and SSRF refusal
- [x] 3.3 Advertise `live-read-v1` only after the complete focused suite passes (CORE-4128)
- [ ] 3.4 Run focused, race, vet, App Store, source, OpenSpec and full Core gates
