## 1. Startup sweep

- [x] 1.1 `Store.ReconcileUnlistedEntityArtwork` lists Entity ids of the shared catalog and open planes
- [x] 1.2 `artwork.Service.SweepUnlistedEntityArtwork` removes Entity artwork directories outside that list
- [x] 1.3 Boot calls the sweep after the candidate-preview reconcile, before the boot unseal

## 2. Tests

- [x] 2.1 A Sealed Library's plane Entity artwork is removed at startup without unsealing; shared
  Entities and stray files keep theirs
