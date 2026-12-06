## ADDED Requirements

### Requirement: Built-in scheduler runs watched Offline Pack reclamation daily

Core SHALL register `offlinepack.ReclaimWatchedJobKind` (`"offline-pack-reclaim-watched"`) with
the background job registry and seed a built-in daily schedule at 04:15 invoking
`offlinePacks.HandleReclaimWatchedJob` for profiles opted into `profile.offline-pack-reclaim-watched`.

#### Scenario: Scheduled reclaim job revokes opted-in watched packs end-to-end

- **WHEN** an `offline-pack-reclaim-watched` job runs for a profile with `"on"` set in
  `profile.offline-pack-reclaim-watched` and a finished ready Offline Pack
- **THEN** `beamfall.jobs.RunOne` executes `HandleReclaimWatchedJob` and revokes that pack
