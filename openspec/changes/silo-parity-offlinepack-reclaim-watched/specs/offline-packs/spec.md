## ADDED Requirements

### Requirement: Watched ready Offline Packs are reclaimed only when all frozen items are watched

For a given `ProfileID`, `Service.ReclaimWatched` SHALL inspect ready Offline Packs belonging to
that profile and revoke a pack only when it contains at least one frozen item and every frozen
`MediaID` in the pack is marked watched for that profile. Revoked packs SHALL have their
on-disk pack storage swept cleanly.

#### Scenario: Partially watched multi-item pack is preserved

- **WHEN** a ready pack contains two items and only one item is marked watched
- **THEN** the pack remains in `ready` state and is not revoked

#### Scenario: Fully watched pack is revoked and reclaimed from disk

- **WHEN** every item in a ready pack is marked watched for its owning profile
- **THEN** `ReclaimWatched` revokes the pack and removes its terminal pack directory on disk

### Requirement: Automated due reclamation applies strictly to opted-in profiles

`Service.ReclaimWatchedDue` (and `Service.HandleReclaimWatchedJob`) SHALL reclaim watched ready
packs only for profiles whose `profile.offline-pack-reclaim-watched` preference is `"on"`.

#### Scenario: Default-off profile packs remain untouched

- **WHEN** a profile has no `profile.offline-pack-reclaim-watched` preference or sets it empty
- **THEN** `ReclaimWatchedDue` leaves its ready watched packs intact
