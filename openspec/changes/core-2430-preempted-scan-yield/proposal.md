# Stop a preempted scan promptly and keep its artwork decisions

Ticket: CORE-2430 (`queue:core:main`).

## Why

On the Tower, scans preempted by a live transcode took 6 to 8 minutes to return, and each one
logged `release local artwork: context canceled`. A scan that keeps working after it was told to
yield competes with the transcode it yielded to, and its dropped artwork releases leave stale
local-artwork references until a later scan.

## What Changes

- The count pass, the single-worker walk and the pipeline walker check the scan context at every
  entry, so skipped entries (below a resume checkpoint, unchanged, excluded) no longer run to the
  end of the tree after cancellation.
- Folder preflight stops at cancellation instead of deciding on probes that never ran.
- A walk that finishes after cancellation returns as stopped and skips the end-of-scan passes.
- A stopped scan writes the artwork decisions of the Media it completed on a context that
  survives the cancellation, bounded to 3 seconds; the embedded-poster refresh waits for the next
  scan.
- The server warns when a preempted job takes 5 seconds or more to return.
