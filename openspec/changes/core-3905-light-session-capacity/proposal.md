# Bound copied-video and audio-only sessions by process cap and egress budget

Ticket: CORE-3905 (`queue:core:main`). Refs #217.

## Why

`sessionSlotCost` charges copied-video and audio-only sessions zero slots, so the transcode cap
never bounds them. Each still holds an FFmpeg process, reads the source and serves its bit rate.

## What Changes

- Every charged session holds one FFmpeg-process unit against `--process-cap` (default 16, 0 = unbounded).
- Every charged session reserves its peak rung bandwidth against `--egress-budget-kbps`; reservations
  may reach 80% of it (default 0 = unbounded).
- Admission refuses before spawn, or preempts per the existing priority rules. Degraded Watch Party
  admission still admits over the limits. Units release when the session's encoder is reaped.

## Storage and direct play

- `--storage-read-budget-kbps` bounds source-storage reads (NAS budget, default 0 = unbounded). A
  session reads at its source's average bit rate (never below its copied egress).
- Direct play holds no FFmpeg process but reserves its average bit rate (file size / duration)
  against egress and storage reads while a request is in flight; parallel Range requests of one
  playback share one reservation. A refused reservation returns 503 with `Retry-After`.
- Scratch bytes keep their existing budget (`SetScratchBudget`); write reservation is bounded
  there, not by a rate.

## Non-goals

Per-Part direct-play reservation (a Part's rate is not the Media's) and a measured write rate.
