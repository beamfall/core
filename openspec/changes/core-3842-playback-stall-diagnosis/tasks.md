## 1. Contract

- [x] 1.1 Specify detection, ranking, bounded local sampling and the admin reads.
- [x] 1.2 Validate the OpenSpec change strictly.

## 2. Implementation

- [ ] 2.1 Add `internal/stalldiag` with pure detection, analysis and a bounded recorder.
- [ ] 2.2 Expose the live encoder's speed and encoded lead and the remote flag of the held decision.
- [ ] 2.3 Accept `rebufferMS` on `reportPlayback` and feed reports to the recorder.
- [ ] 2.4 Run the sampler from the app with the `BEAMFALL_STALL_DIAGNOSIS*` settings.
- [ ] 2.5 Add the admin-only `playbackStalls` and `playbackStallAnalysis` reads and publish the wire contract.
- [ ] 2.6 Add the Manage page in EN and fr-CA.

## 3. Verification

- [ ] 3.1 Table-driven tests: slow transcode, CPU saturation, full upload for a remote viewer, bitrate over the path, server latency spike, the fallback, seeks, pauses and the startup grace.
- [ ] 3.2 Tests for client-reported and inferred incidents, retention and the off switch.
- [ ] 3.3 Graph tests for admin gating, reveal suppression and both analysis inputs.
- [ ] 3.4 Web tests for the Manage page.
- [ ] 3.5 Run the focused checks and the full gate.
