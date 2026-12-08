# Tasks (CORE-3847)

- [x] 1. Rebuffer clock: count `waiting` to `playing`/`canplay` during playback, excluding seeks,
      pauses and startup; vitest for a stall, a seek and a pause
- [x] 2. Progress queue: every `reportPlayback` carries `rebufferMS`; the count resets only on an
      accepted report; vitest for carry-over after a failed report
- [ ] 3. `npm run check`, `npm run typecheck`, focused tests; `make gate`; archive after landing
