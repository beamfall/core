# Tasks

- [x] 1.1 `cmd/featurecheck`: report an over-ceiling surface with an absent sibling root as a
      missing sibling checkout; `-allow-missing-repos` skips it
- [x] 1.2 `cmd/featurecheck/main_test.go`: absent, waived, present-and-proving and
      present-but-unproven sibling cases, and the flag without `-ratchet`
- [x] 1.3 `tools/gate/gate.sh`: pass the waiver for `ALLOW_MISSING_NATIVE_REPOS=1`, refuse it in
      release mode
- [x] 1.4 Document in `AGENTS.md` and the Makefile that gates need sibling checkouts or
      `BEAMFALL_SIBLINGS_ROOT`
- [x] 1.5 A legacy root that a present root replaces is not listed as missing for the replaced
      targets; `tools/gate/gate_scope_test.sh` covers the waiver passthrough and release refusal
- [x] 1.6 `script/client-drm-eme-check_test.sh` and `tools/gate/secret-scan_test.sh`: start
      strict when the canary exports `ALLOW_MISSING_NATIVE_REPOS=1`
- [x] 1.7 `script/crossrepo-conformance.sh`: `ALLOW_MISSING_NATIVE_REPOS=1` skips an absent
      workspace registry outside release mode; `script/crossrepo-conformance_pin_test.sh` starts
      strict and covers the skip and the release refusal
- [x] 1.8 `cmd/featurecheck/main_test.go`: fixture directory mode passes gosec
