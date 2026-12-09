# Advertise measured copy-video HLS peak bandwidth

Ticket: CORE-3878 (`queue:core:main`). Refs #220; supersedes the average-based approach of #210.

## Why

Copy-video HLS cuts segments only at source keyframes, so a VBR source can produce a segment far
above any encode-ladder ceiling. The master playlist advertises a fixed value derived from the top
H.264 rung, which under-advertises such sources and lets clients mis-select or stall.

## What Changes

- A streaming analyzer (O(current segment) memory) measures per-segment video peak at the 4s target.
- Evidence is stored bound to the file `ContentFingerprint` and an algorithm version, written
  atomically by a background scan; playback start never scans.
- The signed grant carries the raw evidence; the decision, token, byte route and HTTP master derive
  one identical rung from it with saturating arithmetic. `AVERAGE-BANDWIDTH` is omitted unless measured.
- Missing, stale or malformed evidence selects a bounded transcode or refusal. The old fixed
  copied-video fallback is never restored.

## Non-goals

Audio-copy bandwidth beyond the configured encoder budget; live and feed streams.
