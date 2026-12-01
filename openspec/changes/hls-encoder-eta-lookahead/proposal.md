# HLS encoder pacing: per-run frontier and ETA-based seek lookahead

Tickets: CORE-0023 (HLS-SEEK-RATE-AWARE-LOOKAHEAD-1, server part) and CORE-0022
(HLS-ENCODE-AHEAD-PACING-1, acceptance tests and frontier hardening) in `queue:core:main`.

## Why

Encode-ahead pacing (pause a live HLS encoder far ahead of the playhead, resume on demand) landed
in 64711fcbb, but its frontier came from the highest segment file at or above the run's base. After
a backward seek or a rung switch, segments left by an earlier generation sit past a gap and were
counted as this run's frontier, so pacing could pause an encoder that had barely started and a
forward seek could wait on segments the encoder was nowhere near. The frontier was also only
refreshed when a request missed it or the encoder was already far ahead, so nothing measured how
fast the encoder actually ran.

The forward-seek rule waited only within a fixed 3 segments (or 16 s of media) of the frontier. An
encoder running at 6x realtime was restarted for a seek it would have served in two seconds, paying
`-ss` and warm-up again and discarding its lead.

## What Changes

- The frontier is the end of the unbroken run of segments from the run's base. Segments past a gap
  belong to an earlier generation and are ignored.
- The stall/pacing watcher refreshes the frontier on every tick (one directory read, off the session
  lock) and folds each advance into a per-run production rate: segments per wall second, EWMA with
  weight 0.5. The rate lives on the encoder run, so a new generation starts without a sample. Time
  spent paused is excluded: a resume moves the rate anchor forward.
- A request past the frontier waits for the running encoder when it is within 3 segments (the floor)
  or, once the run has a rate sample, when `(segment - frontier) / rate` is below
  `PostSeekTranscodeLatencyBudget` (6 s, what a restart is budgeted to cost). Otherwise the encoder
  restarts at the request. A run with no sample keeps today's rule unchanged.
- Pausing stays SIGSTOP/SIGCONT of the encoder's process group (the existing
  `ffmpeg.HLSProcess.Pause`/`Resume`); every waiting reader resumes the encoder before it waits.

## Non-goals

- The web player half of CORE-0023 (a `startLevel` hint in `playbackInfo` and conservative hls.js
  up-switch tuning) needs a wire field and is left to a separate change.
- No dual-rung encoder; no change to the pacing high/low water marks.
