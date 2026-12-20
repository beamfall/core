# Tasks

- [x] 1.1 `cmd/featurecheck`: report an over-ceiling surface with an absent sibling root as a
      missing sibling checkout; `-allow-missing-repos` skips it
- [x] 1.2 `cmd/featurecheck/main_test.go`: absent, waived, present-and-proving and
      present-but-unproven sibling cases, and the flag without `-ratchet`
- [x] 1.3 `tools/gate/gate.sh`: pass the waiver for `ALLOW_MISSING_NATIVE_REPOS=1`, refuse it in
      release mode
- [x] 1.4 Document in `AGENTS.md` and the Makefile that gates need sibling checkouts or
      `BEAMFALL_SIBLINGS_ROOT`
