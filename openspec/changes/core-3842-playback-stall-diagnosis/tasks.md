## 1. Contract

- [x] 1.1 Specify detection, ranking, bounded local sampling and the admin reads.
- [x] 1.2 Validate the OpenSpec change strictly.

## 2. Implementation

- [x] 2.1 Add `internal/stalldiag` with pure detection, analysis and a bounded recorder.
- [x] 2.2 Expose the live encoder's speed and encoded lead and the remote flag of the held decision.
- [x] 2.3 Accept `rebufferMS` on `reportPlayback` and feed reports to the recorder.
- [x] 2.4 Run the sampler from the app with the `BEAMFALL_STALL_DIAGNOSIS*` settings.
- [x] 2.5 Add the admin-only `playbackStalls` and `playbackStallAnalysis` reads and publish the wire contract.
- [x] 2.6 Add the Console › Monitor › Playback stalls page in EN and fr-CA.

## 3. Verification

- [x] 3.1 Table-driven tests: slow transcode, CPU saturation, full upload for a remote viewer, bitrate over the path, server latency spike, the fallback, seeks, pauses and the startup grace.
- [x] 3.2 Tests for client-reported and inferred incidents, retention and the off switch.
- [x] 3.3 Graph tests for admin gating, reveal suppression and both analysis inputs.
- [x] 3.4 Web tests for the Console page.
- [ ] 3.5 Run the focused checks and the full gate.
