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

## Non-goals

Storage read/write and scratch dimensions, direct-play egress reservation, and the 100-session and
latency acceptance tests; they are follow-ups on #217.
