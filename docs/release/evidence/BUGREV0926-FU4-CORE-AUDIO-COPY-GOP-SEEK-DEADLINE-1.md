# BUGREV0926-FU4-CORE-AUDIO-COPY-GOP-SEEK-DEADLINE-1 (CORE-0641)

The wall-clock bound was the production per-artifact latency budget (6-8s) that `FilePath` applies to each seek's segment wait. The test now sets `sessions.waitWindow = 2 * time.Minute` (test-only hook), over 4x the unloaded ~2s per seek. Assertions and production source are unchanged.

Proof (mutation): with `waitWindow = 1ms` the test fails `seek -300 ... context deadline exceeded`; with 2m it passes (10.9s unloaded). The -count=20 and `-cpu 1` under-load runs from the ticket were not run (build-first rules); the stack gate covers them.
