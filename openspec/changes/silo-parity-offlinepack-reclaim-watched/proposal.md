# Offline Pack Reclaim Watched

Tracking: Silo-parity wave S2 (auto-reclaim storage for watched Offline Packs).

## Why

Silo lets users automatically reclaim local download space once items finish watching. Beamfall
Core already supports per-profile client preferences (`profile_client_prefs`) and durable
`playback_progress` watched tracking plus Offline Pack revocation and disk sweeping, but lacks a
service and store sweep that revokes finished Offline Packs automatically for opted-in profiles.

## What Changes

- Define opt-in profile preference key `profile.offline-pack-reclaim-watched` (`"on"`) in
  `internal/store/offline_pack_reclaim.go` without any schema migration.
- Expose `WatchedMediaForProfile` and `ProfilesWithReclaimWatched` on `store.Store` and the
  narrow `offlinepack.Store` interface.
- Implement `Service.ReclaimWatched`, `Service.ReclaimWatchedDue`, `Service.HandleReclaimWatchedJob`,
  and `ReclaimWatchedJobKind` in `internal/offlinepack/reclaim.go`.
- Add unit and `-race` tests in `internal/offlinepack/reclaim_test.go`.

## Non-goals

- Default stays off (opt-in only); no automatic migration or background schedule registration changes.
- Client UI toggle wiring and HTTP preferences endpoints stay in their follow-up slice.
