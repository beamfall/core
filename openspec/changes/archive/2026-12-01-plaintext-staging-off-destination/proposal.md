# Keep plaintext backup staging off the destination and fail closed on scratch

Tickets: CORE-3740 and CORE-3741 (`queue:core:main`); also resolves the main-branch staging
reported as CORE-0736.

## Why

A backup copied the full plaintext snapshot (databases, `secrets/`, `tls/`, the stream-token key and
the Library key bundle) into `.beamfall-backup-staging-*` on the backup destination before sealing
it. Only a defer removed it, so a crash, OOM kill or power loss left plaintext secrets on what is
often a NAS share, USB disk or cloud-synced folder, and nothing ever swept it.

Artwork import scratch can hold an upload's plaintext source. Startup must refuse to serve while it
cannot be erased, with an error that tells the operator what to fix.

## What Changes

- The plaintext snapshot is staged under `<data dir>/.backup-staging/` (mode 0700). Only the sealed
  envelope and its receipt are written to the destination.
- Every backup, every prune and startup remove leftover staging in `<data dir>/.backup-staging/`;
  every backup and prune also remove legacy `.beamfall-backup-staging-*` directories on the
  destination. Removal goes through `os.Root`, so a planted symlink is unlinked, never followed.
  A per-store lock keeps sweeps from touching a live backup's staging.
- A backup destination inside the staging root is refused.
- Startup refuses to start, naming the path and the fix, when artwork import scratch or backup
  staging cannot be erased.

## Non-goals

- No change to the backup envelope, receipt or restore format.
