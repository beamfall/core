## 1. Wiring

- [x] 1.1 Type `offlinepack.ReclaimWatchedJobKind` as `store.JobKind("offline-pack-reclaim-watched")`
- [x] 1.2 Register `ReclaimWatchedJobKind` handler and `Daily(4, 15)` built-in schedule in `internal/app/app.go`
- [x] 1.3 Add Console job labels and descriptions for `"offline-pack-reclaim-watched"`

## 2. Verification

- [x] 2.1 Update `TestAppSchedulesMaintenanceWithoutBootHerd` and add `TestAppRunsOfflinePackReclaimWatchedJob` in `internal/app/app_test.go`
- [ ] 2.2 Verify CI `gate` and `race` workflows pass on PR
