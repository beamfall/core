# Add initial live-transcode scratch admission accounting

## Ticket

CORE-214

## Why

Live HLS concurrency is bounded by encoder slots, but each admitted encoder can write an
encode-ahead window into scratch without reserving disk. Several high-bitrate sessions can
therefore exhaust a small NAS or container scratch volume even though every individual session
is within its transcode-slot limit.

## What changes

- Reserve a bounded per-session scratch allowance before the first FFmpeg process starts, derived
  from the largest offered rung peak and its encode-ahead duration.
- Enforce an optional operator maximum and preserve an operator-selected headroom, defaulting to
  the larger of 5 GiB or ten percent of the scratch filesystem.
- Account reservations under the session transition lock without walking scratch directories;
  filesystem capacity is probed before taking that lock.
- Keep a reservation through cleanup debt and release it only after the directory is removed.
- Fail admission as transcode capacity before FFmpeg starts when capacity cannot be established.
- Route encrypted output and ordinary known-duration segment output through an authenticated
  loopback sink that admits exact retained bytes before writing them, extending the cumulative
  reservation in encode-ahead tranches.
- Re-probe filesystem headroom before resuming a paused encoder.

## What does not change

- Encoder-slot, Profile concurrency, priority, and bitrate-cap policy remain independent.
- Startup orphan cleanup and cleanup-debt retry behavior remain authoritative for files left by a
  crash.
- This foundation does not yet expose the planned operator metrics or priority-aware disk
  preemption. Those remain follow-up work before CORE-214 can close.

## Remaining issue scope

This draft now prototypes exact pre-publication retained-byte accounting for encrypted output and
every ordinary live output shape: uniform-grid, keyframe-copy, unknown-duration event, and composed
picture. External writers remain inherently outside Core's reservation authority; Core re-probes
before tranche extension and SIGCONT, then refuses future growth when they consume the reserve.
Operator metrics, priority-aware reclamation, and the hosted adversarial NAS evidence remain linked
follow-up work before CORE-214 can close.
