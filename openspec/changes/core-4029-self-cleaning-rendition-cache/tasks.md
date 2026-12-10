## 1. Store

- [x] 1.1 `CleanPlaybackRenditionCache`: media-gone, source-gone, superseded, idle, value-ranked budget
- [x] 1.2 Value-ranked `EvictPlaybackRenditionsOverBudget`
- [x] 1.3 Store tests for each reason, grace periods and value order

## 2. Playback

- [x] 2.1 `CleanPrecomputeCache`: catalog pass, byte removal, stale staging
- [x] 2.2 `EffectivePrecomputeBudget` and governor `SetBudget`
- [x] 2.3 Lookup hit/miss and sweep stats
- [x] 2.4 Planner cool-down for recently evicted renditions
- [x] 2.5 Tests: bytes and staging, adaptive budget, governor concurrency under -race

## 3. App and API

- [x] 3.1 Startup pass and hourly job use the effective budget
- [x] 3.2 `playbackRenditionCache` fields and wire goldens

## 4. Watched rule (owner scope addition)

- [x] 4.1 Store `EvictWatchedPlaybackRenditions` and the `watched` reason in the hourly pass
- [x] 4.2 `playback.precompute.drop-watched` job, queued by a `WatchedObserver`
- [x] 4.3 Tests: two Profiles, idempotence, in-use grace, job and bytes

## 5. Review fixes

- [x] 5.1 Eviction CAS checks last use; budget eviction spares in-use renditions
- [x] 5.2 One cleanup pass at a time; bytes freed counts only removed renditions
- [x] 5.3 Staging: refuse symlinks, recursive staleness
- [x] 5.4 Probe the cache volume; zero budget empties the cache at startup; overflow keeps the cap
- [x] 5.5 Library precompute Schedules plan against the effective budget (CORE-4063)
- [x] 5.6 The hourly pass removes published directories no ready row references, such as purged Media's, skipping while an Encrypted Library is sealed (CORE-4033)
