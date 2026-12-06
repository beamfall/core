## 1. Store queries

- [x] 1.1 Define `ProfileOfflinePackReclaimWatchedPrefKey` (`"profile.offline-pack-reclaim-watched"`) in `internal/store/offline_pack_reclaim.go`
- [x] 1.2 Implement `WatchedMediaForProfile` and `ProfilesWithReclaimWatched` on `*store.Store`

## 2. Offline Pack service

- [x] 2.1 Add `WatchedMediaForProfile` and `ProfilesWithReclaimWatched` to `offlinepack.Store`
- [x] 2.2 Implement `ReclaimWatched`, `ReclaimWatchedDue`, and `HandleReclaimWatchedJob` in `internal/offlinepack/reclaim.go`

## 3. Verification

- [x] 3.1 Add unit and concurrency (`-race`) tests in `internal/offlinepack/reclaim_test.go`
- [ ] 3.2 Verify CI `gate` and `race` workflows pass on PR
