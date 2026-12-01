## 1. Server

- [x] 1.1 Frontier scan returns the end of the contiguous run from base
- [x] 1.2 Per-run production-rate EWMA folded on every accepted frontier advance, paused time excluded
- [x] 1.3 Stall/pacing watcher refreshes the frontier every tick; pause check reads the cached frontier
- [x] 1.4 Forward-seek lookahead waits by encoder ETA once a rate sample exists; fixed floor otherwise

## 2. Tests

- [x] 2.1 Pause past the high-water mark, hysteresis, resume of the same process, admission kept, reap of a paused session
- [x] 2.2 Rate EWMA ignores paused time and idle scans
- [x] 2.3 ETA decision table, and FilePath seek served by a fast encoder vs restart of a slow one
- [x] 2.4 Frontier ignores segments past a gap

## 3. Pacing lead and web ABR

- [x] 3.1 Single 8-segment pacing lead replaces the 16/6 water marks
- [x] 3.2 On-demand producer test: pause past segment 2 + lead, segment 3 resumes the same process
- [x] 3.3 Web player starts hls.js on the sustainable rung with a seeded estimate and a 0.5 up-switch
      factor (`hlsConfig.ts`), with config and player tests

## 4. Deferred

- [ ] 4.1 Manual macOS receipts for CORE-0022 and CORE-0023 under `docs/release/evidence/`
