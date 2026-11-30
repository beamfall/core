# Tasks (CORE-3772)

## 1. Slice 1: normalization package

- [x] 1.1 `internal/livesource`: Source, Slot, Window types; NormalizeLineup, NormalizeSchedule, NowNext
- [x] 1.2 Unit tests: key rules, duplicates, caps, natural order, clipping, overlap repair, now/next
- [x] 1.3 Arch whitelist entry as a stdlib-only leaf
- [x] 1.4 `live-tv` row in testing/features.yaml

## 2. Slice 2: store

- [x] 2.1 Catalog migration for Live Sources and Schedule Slots; refuse Encrypted Libraries
- [x] 2.2 Atomic replace-per-ingest and prune; store tests
- [x] 2.3 Regenerate the backup fixture and seed-schema fingerprint; recheck the migration ordinal against origin/main
- [x] 2.4 Route lineup departures through the recoverable trash (activity entry, media.deleted, trash-disabled refusal), keep the locator for restore, and never restore a Live Source someone trashed
- [x] 2.5 Compose the caller's certification ceiling into lineup, guide and locator reads (the locator read as at the byte gate)

Not in this slice: ADR-0244 D5 rating-based withholding of individual Schedule Slots belongs to the
graph slice. The store keeps each slot's rating and filters only by the Live Source's own Media.

## 3. Gate and archive

- [ ] 3.1 `corvint-tasks gate run` on the landing head (orchestrator)
- [ ] 3.2 Archive this change after landing
