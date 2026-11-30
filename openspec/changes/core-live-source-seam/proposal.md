# Core live-source seam: lineup and schedule normalization

Ticket: CORE-3772 (`queue:core:main`), slice 1 of the core live-source seam (ADR-0244).

## Why

ADR-0244 puts Live TV in 1.0 as a generic seam: plugins supply linear sources and guide data,
and core keeps a lineup of Live Sources and a rolling window of Schedule Slots per live Library.
Provider data is untrusted and messy (duplicate keys, overlapping airings, airings with no
duration, guides that run months ahead), so core needs one place that turns it into a bounded,
ordered, non-overlapping model before anything is stored or served.

## What Changes

- New stdlib-only leaf package `internal/livesource`:
  - `NormalizeLineup` validates Live Source keys and opaque locators (no origin URL or
    credential), trims text, rejects duplicate keys, caps the lineup size and sorts by display
    number in natural order, then title.
  - `NormalizeSchedule` drops slots with no duration or an unknown Live Source, clips slots to a
    window of at most 14 days 6 hours (`RollingWindow`: 6 hours back, 14 days ahead), sorts per
    source, repairs overlaps so a later start truncates the earlier slot, drops slots that share a start, and caps the slot count per source.
  - `NowNext` returns the airing and the following slot for a Live Source at an instant.
- `internal/conformance/arch_test.go` whitelists the package as a leaf.
- `testing/features.yaml` gains the `live-tv` feature row with one ticket per surface.

The package uses the ADR-0244 vocabulary (Live Source, lineup, Schedule Slot) and no domain
words, so the vocabulary firewall holds.

## Non-goals

- Catalog tables, the Media projection, ingest replacement and pruning: slice 2 of CORE-3772.
- Provider wiring and refresh (CORE-3773), graph reads (CORE-3774), tune (CORE-3775).
- DVR and timeshift (ADR-0244 D8, CORE-3785).

## Failure modes

- A lineup with an invalid or duplicate key, or over the size cap, is refused with an error that
  names the offending key, so an ingest never stores a partial lineup.
- Schedule problems are repaired, not refused: one bad airing must not blank the whole guide.
  `NormalizeSchedule` reports how many slots it dropped or truncated.
