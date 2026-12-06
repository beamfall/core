# Schedule watched Offline Pack reclamation in Core

Tracking: Silo-parity wave W1 (wire ReclaimWatchedJobKind into jobs & schedule).

## Why

PR #270 landed `Service.HandleReclaimWatchedJob`, `ReclaimWatchedDue`, and the opt-in
`profile.offline-pack-reclaim-watched` preference, but neither `jobs.Registry` nor `schedule.Service`
registered the job kind, so no opted-in profile's watched packs were automatically reclaimed.

## What Changes

- Align `offlinepack.ReclaimWatchedJobKind` to `store.JobKind("offline-pack-reclaim-watched")`.
- Register `offlinepack.ReclaimWatchedJobKind` in `app.New` (`jobRegistry.Register`) calling
  `offlinePacks.HandleReclaimWatchedJob(ctx)`.
- Register the built-in daily schedule (`Daily(4, 15)`) in `registerBuiltInSchedules`.
- Add `"offline-pack-reclaim-watched"` label and description metadata in the Console job display maps
  and test job registration/execution in `internal/app/app_test.go`.

## Non-goals

- Default stays opt-in per profile (`profile.offline-pack-reclaim-watched = "on"`).
- Client UI toggle changes are separate follow-up work.
