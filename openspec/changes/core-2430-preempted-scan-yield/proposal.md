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
- A stopped scan writes the artwork releases of the Media whose completion it committed on a
  context that survives the cancellation, bounded to 3 seconds. The bound covers store and local
  cache writes: the embedded-poster refresh and container sidecar imports read the share, so a
  stopping scan drops them, along with any write the bound cuts off. Dropped decisions return only
  with the next fresh full scan. Skipping the imports also keeps a flush after a lost lease from
  racing the new owner, since an import is not fenced by observedAt.
- The server warns when a preempted job takes 5 seconds or more to return.

## Known limits

- A cancellation that arrives during a running scan's end-of-walk artwork flush gets no stopping
  treatment: the flush already runs on the scan context, so a share read in flight (an
  embedded-poster refresh or container import) finishes before the scan returns, and the remaining
  decisions are dropped rather than written under the grace.
