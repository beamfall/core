# Tasks

- [x] 1. Tests reproduce the unguarded admissions (offline replay and backdated `reportPlayback`)
  with the check disabled.
- [x] 2. Unguarded reports are ignored by event time against the Media fence, the all-Media fence
  and the owner's newest history deletion; the offline replay path checks the owner tombstone.
- [x] 3. `replayOfflineEngagement` answers `rejected`; `reportPlayback` answers success.
- [x] 4. Fences are always written, kept for the replay window, then folded into the all-Media
  fence; a sealed Encrypted Library purge writes the all-Media fence.
- [x] 5. Focused store and graph tests with `-race`, gofmt, golangci-lint and
  `openspec validate --all --strict`.
